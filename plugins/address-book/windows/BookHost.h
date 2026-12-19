#pragma once
#include "HostInternal.h"
#include "ManagedMode.h"
#include "BookBridge.h"
#include "I18n.h"
#include <thread>

namespace tv::host_detail::book {
inline std::string invoke(const char* op, const std::string& a = {}, const std::string& b = {},
                          const std::string& c = {}, const std::string& d = {}) {
    static const auto dir = i18n::toUtf8(bookDirectory());
    return trbook::call(dir, op, a, b, c, d);
}
inline std::string origin(const Req& r) { return "https://" + r.get_header_value("Host"); }
inline bool allowed(const Req& r) {
    return invoke("allow", origin(r), r.get_header_value("Cookie"), r.method, r.path) == "OK";
}
inline bool failed(const std::string& value) { return value.empty() || value.front() == '!'; }

// Called only after the platform has checked Tailscale, authority and Origin.
inline bool handled(const Req& r, Res& res) {
    auto reject = [&] { replyError(res, "Managed access required.", 403); return true; };
    res.set_header("Cache-Control", "no-store");
    if (r.method == "POST" && r.path == "/api/managed/begin") {
        auto result = invoke("begin", origin(r));
        auto split = result.find('\n');
        if (failed(result) || !split || split == std::string::npos) return reject();
        res.set_header("Set-Cookie", result.substr(0, split) + "; Secure; HttpOnly; SameSite=Strict; Path=/");
        res.set_content(result.substr(split + 1), "application/json");
        return true;
    }
    if (r.method == "POST" && r.path == "/api/managed/poll") {
        auto result = invoke("poll", origin(r), r.get_header_value("Cookie"));
        if (failed(result)) return reject();
        res.set_content(std::move(result), "application/json");
        return true;
    }
    if (allowed(r)) {
        if (r.method == "GET" && r.path == "/api/managed/current") {
            res.status = 204;
            return true;
        }
        return false;
    }
    if (r.method == "GET" && (r.path == "/" || r.path == "/index.html" || r.path.starts_with("/display/"))) {
        auto page = invoke("page");
        if (failed(page)) return reject();
        res.set_header("X-Frame-Options", "DENY");
        res.set_header("Referrer-Policy", "no-referrer");
        res.set_content(std::move(page), "text/html; charset=utf-8");
        return true;
    }
    return reject();
}
inline std::mutex trackedMutex;
struct Tracked { std::string id; bool notified = false; };
inline std::vector<Tracked> tracked;
struct Reservation {
    std::string token;
    bool reserve(const Req& r) {
        auto result = invoke("reserve", origin(r), r.get_header_value("Cookie"), r.body);
        if (failed(result)) return false;
        token = std::move(result);
        return true;
    }
    bool bind(const std::string& id) {
        if (invoke("bind", token, id) != "OK") return false;
        std::lock_guard lock(trackedMutex);
        tracked.push_back({id});
        token.clear();
        return true;
    }
    ~Reservation() { if (!token.empty()) invoke("fail", token); }
};

// Network refresh in the host's maintenance thread may block, so supervise
// expiration independently. Release the last media reference outside the lock.
inline std::jthread watch(SessionMap& sessions, std::mutex& mutex) {
    if (!managedHost()) return {};
    return std::jthread([&](std::stop_token stop) {
        while (!stop.stop_requested()) {
            auto id = invoke("expired");
            bool unavailable = id.starts_with("!");
            std::vector<std::shared_ptr<Session>> ended;
            {
                std::lock_guard lock(mutex);
                for (auto it = sessions.begin(); it != sessions.end();) {
                    if (unavailable || it->first == id) {
                        ended.push_back(std::move(it->second.session));
                        it = sessions.erase(it);
                    } else ++it;
                }
            }
            ended.clear();
            std::vector<std::string> gone, connected;
            {
                std::scoped_lock lock(mutex, trackedMutex);
                for (auto entry = tracked.begin(); entry != tracked.end();) {
                    auto it = sessions.find(entry->id);
                    if (it == sessions.end()) {
                        gone.push_back(entry->id);
                        entry = tracked.erase(entry);
                        continue;
                    }
                    if (!entry->notified && it->second.session->diagnostics().connectedAtMs) {
                        connected.push_back(entry->id);
                        entry->notified = true;
                    }
                    ++entry;
                }
            }
            for (const auto& key : connected) invoke("connected", key);
            for (const auto& key : gone) invoke("ended", key);
            if (id.empty() || unavailable) Sleep(100);
        }
        invoke("stop");
    });
}
inline void refresh(const std::string& authority) {
    if (bookDirectory().empty()) return;
    if (GetFileAttributesW((bookDirectory() + L"\\device.json").c_str()) == INVALID_FILE_ATTRIBUTES) {
        if (managedHost()) invoke("stop");
        return;
    }
    if (authority.empty() || invoke("host", "https://" + authority, updater::currentVersion()) != "OK")
        invoke("stop");
}
} // namespace tv::host_detail::book
