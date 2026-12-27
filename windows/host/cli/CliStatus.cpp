#include "CliInternal.h"
#include "ManagedMode.h"
#include "DirectNetwork.h"
#include "Preferences.h"
#include "media/VirtualDisplayPolicy.h"
#include <windows.h>
#include <algorithm>
#include <cmath>
#include <cstdio>

namespace tv::cli {
namespace {

std::string windowsVersionString() {
    using RtlGetVersionFn = LONG(WINAPI*)(OSVERSIONINFOW*);
    OSVERSIONINFOW vi{};
    vi.dwOSVersionInfoSize = sizeof(vi);
    if (HMODULE nt = GetModuleHandleW(L"ntdll.dll")) {
        auto fn = reinterpret_cast<RtlGetVersionFn>(GetProcAddress(nt, "RtlGetVersion"));
        if (fn && fn(&vi) == 0) {
            return std::to_string(vi.dwMajorVersion) + "." +
                   std::to_string(vi.dwMinorVersion) + "." +
                   std::to_string(vi.dwBuildNumber);
        }
    }
    return "unknown";
}

} // namespace

int emitStatus(const JsonDoc& statusDoc, bool /*includePeers*/) {
    auto status = statusDoc.root();
    if (auto info = status.str("serverStatus"); !info.empty()) {
        if (!status["sessionActive"].isBool()) return 1;
        std::fputs(status.boolean("sessionActive") ? "Sessions: 1\n" : "Sessions: none\n", stdout);
        std::fprintf(stdout, "%s\n", info.c_str());
        return 0;
    }
    std::string url = status.str("url");
    std::string netErr = status.str("networkError");
    auto updateObj = status["update"];
    std::string version = updateObj.str("current");
    if (version.empty()) version = updateObj.str("currentVersion");
    std::string availableVersion = updateObj.str("available");
    auto displays = status["displays"];
    auto directObj = status["direct"];
    const bool directEnabled = directObj.boolean("enabled", false);
    const std::string directErr = directObj.str("error");
    const bool directListening = directObj.boolean("listening", directEnabled && directErr.empty());
    const bool directReady = directEnabled && directListening && directErr.empty();

    std::vector<std::string> actions;
    if (url.empty() && !directReady) {
        if (directEnabled && !directErr.empty()) {
            actions.push_back(directErr);
        } else {
            actions.push_back(netErr.empty() ? "Register this PC in the server panel or enable LAN." : netErr);
        }
    }
    if (!displays.isArray() || displays.size() == 0) {
        actions.push_back("No active display detected. Connect or enable a display to share this PC.");
    }
    const bool ready = actions.empty();
    std::vector<std::string> hints;
    std::fprintf(stdout, "Device:   %s\n", status.str("name", "This PC").c_str());
    if (!version.empty()) {
        if (!availableVersion.empty() && availableVersion != version) {
            std::fprintf(stdout, "Version:  %s (%s available; run `tailremote update`)\n",
                         version.c_str(), availableVersion.c_str());
        } else {
            std::fprintf(stdout, "Version:  %s\n", version.c_str());
        }
    }
    {
        std::string codecs;
        status["codecs"].forEachArray([&](JsonVal c) {
            if (c.isString()) {
                if (!codecs.empty()) codecs += ",";
                codecs += c.str();
            }
        });
        if (codecs.empty()) codecs = "none";
        const char* service = status.boolean("remoteUnlock", false) ? "installed" : "none";
        const bool vddInstalled = status.boolean("virtualDisplayDriverInstalled", false);
        const bool vddDisabled = status.boolean("virtualDisplayDriverDisabled", false);
        const char* vdd = vdd::policy::cliVddStatusLabel(vddInstalled, vddDisabled);
        if (vddDisabled) {
            hints.push_back("Virtual Display Driver is disabled in Device Manager. Enable it under Display adapters to add a virtual display.");
        }
#if defined(_M_ARM64) || defined(__aarch64__)
        const char* arch = "arm64";
#elif defined(_M_X64) || defined(__x86_64__)
        const char* arch = "x64";
#else
        const char* arch = "x86";
#endif
        std::string hostLine = "Windows " + windowsVersionString() + " (" + arch +
                               "), service=" + service + ", codecs=" + codecs + ", vdd=" + vdd;
        if (status["lastServiceChildExitCode"].isNum()) {
            hostLine += ", lastChildExit=" + std::to_string(status.i64("lastServiceChildExitCode", 0));
            const std::string exitAt = status.str("lastServiceChildExitAt");
            if (!exitAt.empty()) hostLine += " @ " + exitAt;
        }
        std::fprintf(stdout, "Host:     %s\n", hostLine.c_str());
    }
    std::fprintf(stdout, "Status:   %s\n", ready ? "Ready" : "Action required");
    std::fprintf(stdout, "URL:      %s\n", url.empty() ? "(unavailable)" : url.c_str());
    if (directEnabled) {
        auto d = status["direct"];
        std::fprintf(stdout, "Direct:   enabled (port %d)\n", d.i32("port", int(DirectConfig::kDefaultPort)));
        d["urls"].forEachArray([](JsonVal u) {
            if (u.isString()) std::fprintf(stdout, "  - %s\n", u.str().c_str());
        });
    } else {
        std::fputs("Direct:   disabled\n", stdout);
    }
    if (!displays.isArray() || displays.size() == 0) {
        std::fputs("Displays: none\n", stdout);
    } else {
        std::fputs("Displays:\n", stdout);
        displays.forEachArray([](JsonVal d) {
            std::string dispName = d.str("name");
            if (dispName.empty()) dispName = d.str("id");
            if (dispName.empty()) dispName = "Display";
            const int width = d.i32("width", 0);
            const int height = d.i32("height", 0);
            const int pixelWidth = d.i32("pixelWidth", 0);
            const int pixelHeight = d.i32("pixelHeight", 0);
            const int hz = static_cast<int>(std::lround(d.num("refreshRate", 0.0)));

            std::vector<std::string> meta;
            if (width > 0 && height > 0) {
                meta.push_back(std::to_string(width) + "x" + std::to_string(height));
            }
            if (pixelWidth > 0 && pixelHeight > 0 && (pixelWidth != width || pixelHeight != height)) {
                meta.push_back(std::to_string(pixelWidth) + "x" + std::to_string(pixelHeight) + " px");
            }
            if (hz > 0) {
                meta.push_back(std::to_string(hz) + "Hz");
            }
            if (d.boolean("primary", false)) meta.push_back("primary");
            if (d.boolean("isVirtual", false)) meta.push_back("virtual");
            if (d.boolean("hdr", false)) meta.push_back("HDR");
            const std::string gpu = d.str("gpu");
            if (!gpu.empty()) meta.push_back(gpu);

            if (meta.empty()) {
                std::fprintf(stdout, "  - %s\n", dispName.c_str());
            } else {
                std::string joined;
                for (size_t i = 0; i < meta.size(); ++i) {
                    if (i > 0) joined += ", ";
                    joined += meta[i];
                }
                std::fprintf(stdout, "  - %s (%s)\n", dispName.c_str(), joined.c_str());
            }
        });
    }
    auto sessions = status["sessions"];
    const int connections = status.i32("connections", 0);
    if (sessions.isArray() && sessions.size() > 0) {
        std::fputs("Sessions:\n", stdout);
        sessions.forEachArray([](JsonVal sess) {
            const int width = sess.i32("width", 0);
            const int height = sess.i32("height", 0);
            const int fps = static_cast<int>(std::lround(sess.num("fps", 0.0)));
            const std::string encoder = sess.str("encoder");
            const std::string codec = sess.str("codec");
            const std::string capture = sess.str("capture");
            const std::string colorConvert = sess.str("colorConvert");
            const std::string networkPath = sess.str("networkPath");
            const bool isDirect = sess.boolean("direct", false);
            const std::string connState = sess.str("connectionState");
            const std::string iceState = sess.str("iceState");
            const bool hasFrames = sess["framesEncoded"].isNum();
            const int64_t framesEncoded = sess.i64("framesEncoded", 0);

            std::vector<std::string> meta;
            if (width > 0 && height > 0) {
                meta.push_back(std::to_string(width) + "x" + std::to_string(height));
            }
            if (fps > 0) {
                meta.push_back(std::to_string(fps) + "fps");
            }
            if (!encoder.empty()) {
                meta.push_back(encoder);
            } else if (!codec.empty()) {
                meta.push_back(codec);
            }
            if (!capture.empty()) {
                meta.push_back(capture);
            }
            if (!colorConvert.empty()) {
                meta.push_back(colorConvert);
            }
            if (!networkPath.empty()) {
                meta.push_back(networkPath);
            } else if (isDirect) {
                meta.push_back("direct");
            }
            if (!connState.empty()) {
                meta.push_back(connState);
            }
            if (!iceState.empty() && iceState != "connected") {
                meta.push_back("ice=" + iceState);
            }
            if (hasFrames) {
                meta.push_back("frames=" + std::to_string(framesEncoded));
            }

            if (!meta.empty()) {
                std::string joined;
                for (size_t i = 0; i < meta.size(); ++i) {
                    if (i > 0) joined += ", ";
                    joined += meta[i];
                }
                std::fprintf(stdout, "  - %s\n", joined.c_str());
            } else {
                const std::string id = sess.str("id");
                std::fprintf(stdout, "  - %s\n", id.empty() ? "active" : id.c_str());
            }
        });
    } else if (connections > 0) {
        std::fprintf(stdout, "Sessions: %d\n", connections);
    } else {
        std::fputs("Sessions: none\n", stdout);
    }
    const std::string lastSessionErr = status.str("lastSessionError");
    if (!lastSessionErr.empty()) {
        std::fprintf(stdout, "LastError: %s\n", lastSessionErr.c_str());
    }
    if (!actions.empty()) {
        std::fputs("\nAction required:\n", stdout);
        for (const auto& item : actions) {
            std::fprintf(stdout, "  - %s\n", item.c_str());
        }
    }
    if (!hints.empty()) {
        std::fputs("\nHints:\n", stdout);
        for (const auto& item : hints) {
            std::fprintf(stdout, "  - %s\n", item.c_str());
        }
    }
    if (!actions.empty() || !hints.empty()) {
        std::fputs("\nHelp:     https://tailremote.com/SKILL.md\n", stdout);
    }
    std::fflush(stdout);
    return 0;
}

int runStatus() {
    auto status = fetchStatus();
    if (!status) {
        std::fputs("Status:   Not running\n", stderr);
        std::fputs("\nAction required:\n  - TailRemote is not running. Run `tailremote start`.\n", stderr);
        std::fflush(stderr);
        return 1;
    }
    return emitStatus(*status, true);
}

} // namespace tv::cli
