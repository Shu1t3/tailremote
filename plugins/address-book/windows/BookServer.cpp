#include <winsock2.h>
#include "BookServer.h"
#include "BookBridge.h"
#include "../native/remote.h"
#include "ManagedMode.h"
#include "I18n.h"
#include "SettingsStore.h"
#include <algorithm>
#include <thread>

namespace tv::host_detail::book {
namespace {
struct Connection {
    TRBookRemoteFn call;
    uint64_t id;
    // Destroy the session before its callback context.
    std::unique_ptr<Session> session;

    bool active() const {
        return call(TR_BOOK_ABI, TRB_ACTIVE, id, nullptr, 0, 0, 0) == 1;
    }
    void fail() const {
        call(TR_BOOK_ABI, TRB_FAILED, id, nullptr, 0, 0, 0);
    }
    static int send(void* ctx, const uint8_t* data, size_t n) {
        auto self = static_cast<Connection*>(ctx);
        if (!n || n > 2048) return -1;
        return self->call(TR_BOOK_ABI, TRB_SEND, self->id, const_cast<uint8_t*>(data), int(n), 0, 0);
    }
    bool offer(Rtc& rtc, const Display& display, const TRBookEvent& e) {
        if (!active() || e.length <= 0 || size_t(e.length) > sizeof(e.bytes)) return false;
        Session::External external{
            {TAILRTC_TRANSPORT_VERSION, sizeof(tailrtc_transport_t), this, send, [](void*) {}},
            [this] { return active(); },
            [this] { call(TR_BOOK_ABI, TRB_STARTED, id, nullptr, 0, 0, 0); },
            [this](const uint8_t* p, size_t n) {
                return n <= 259 && call(TR_BOOK_ABI, TRB_INPUT, id, const_cast<uint8_t*>(p), int(n), 0, 0) == 1;
            }
        };
        session = std::make_unique<Session>(rtc, display, 30, 4000000, true, nullptr, nullptr, std::move(external));
        std::string answer, error;
        std::string sdp(reinterpret_cast<const char*>(e.bytes), e.length);
        if (!session->valid() || !active() ||
            !session->answer(sdp, {}, true, answer, error, "H264")) return false;
        return call(TR_BOOK_ABI, TRB_ANSWER, id, answer.data(), int(answer.size()), 0, 0) == 1;
    }
    bool dispatch(int kind, const TRBookEvent& e, const std::vector<Display>& outputs) {
        if (!active() || !session) return false;
        switch (kind) {
        case TRB_READY: return session->externalReady();
        case TRB_PACKET:
            return e.length > 0 && e.length <= 2048 && session->externalReceive(e.bytes, size_t(e.length));
        case TRB_AUDIO: return session->externalAudio(e.a != 0);
        case TRB_DISPLAY:
            return e.a > 0 && size_t(e.a) <= outputs.size() &&
                   session->switchDisplay(outputs[e.a - 1], std::nullopt, std::nullopt);
        case TRB_QUALITY:
            return e.a >= 1 && e.a <= 120 && e.b >= 1 && e.b <= 100000 &&
                   session->updateStream(e.a, e.b * 1000);
        default: return false;
        }
    }
};

// A single consumer owns session creation, packet delivery and destruction.
// Grant expiry and revocation run independently in the DLL, including while
// a screen switch blocks the consumer.
void pump(TRBookRemoteFn run, HostState& state, const std::vector<Display>& outputs,
          std::atomic_bool& quitting, std::stop_token stop, std::atomic_bool& sessionActive) {
    std::unique_ptr<Connection> stream;
    auto event = std::make_unique<TRBookEvent>();
    auto nextCheck = GetTickCount64();
    auto refreshKey = nextCheck + 5000;
    int previousFrames = 0;
    auto nextStats = nextCheck;
    while (!stop.stop_requested() && !quitting) {
        auto& e = *event;
        int kind = run(TR_BOOK_ABI, TRB_NEXT, 0, &e, sizeof(e), 0, 0);
        if (kind < 0) break;
        if (stream && !stream->active()) stream.reset();
        if (kind == TRB_OFFER && !stream) {
            sessionActive = true;
            stream = std::make_unique<Connection>();
            stream->call = run;
            stream->id = e.id;
            if (!stream->offer(state.rtc, outputs.front(), e)) {
                stream->fail();
                stream.reset();
            } else {
                previousFrames = 0;
                nextStats = GetTickCount64() + 1000;
                SetThreadExecutionState(ES_CONTINUOUS | ES_DISPLAY_REQUIRED | ES_SYSTEM_REQUIRED);
            }
        } else if (kind && stream && e.id == stream->id) {
            if (kind == TRB_END || !stream->dispatch(kind, e, outputs)) {
                stream->fail();
                stream.reset();
            }
        }
        sessionActive = bool(stream);
        const auto now = GetTickCount64();
        if (now >= refreshKey) {
            settings::refreshLocalKeyAcl({}, true);
            refreshKey = now + 5000;
        }
        if (now < nextCheck) continue;
        nextCheck = now + 40;
        if (stream) {
            auto& session = *stream->session;
            if (session.expired() || !session.externalTick()) {
                stream->fail();
                stream.reset();
            } else if (now >= nextStats) {
                auto stats = session.stats;
                std::lock_guard lock(stats->mutex);
                run(TR_BOOK_ABI, TRB_STATS, stream->id, nullptr, 0,
                    std::max(0, stats->frames - previousFrames), stats->targetBitrate / 1000);
                previousFrames = stats->frames;
                nextStats = now + 1000;
            }
        }
        if (!stream) SetThreadExecutionState(ES_CONTINUOUS);
    }
    run(TR_BOOK_ABI, TRB_STOP, 0, nullptr, 0, 0, 0);
    stream.reset();
    sessionActive = false;
    SetThreadExecutionState(ES_CONTINUOUS);
}
} // namespace

bool serveIndependent(HostState& state, std::atomic_bool& quitting, std::string* err) {
    auto run = trbook::remote(trbook::module());
    enum class State { Missing, Waiting, Inactive, Running };
    std::atomic<State> status{run ? State::Waiting : State::Missing};
    std::atomic_bool sessionActive{false};
    http::Server server;
    if (!server.wsaOk() || !server.bind_to_port("127.0.0.1", state.port)) {
        if (err) *err = "Local status unavailable";
        return false;
    }
    auto dir = i18n::toUtf8(bookDirectory());
    server.set_pre_routing_handler([&](const Req& r, Res& res) {
        res.set_header("Cache-Control", "no-store");
        if (r.method != "GET" || r.path != "/api/status" || r.get_header_value("Host") != state.localHost ||
            r.has_header("X-Forwarded-For") ||
            !constantTimeEqual(r.get_header_value(settings::kLocalKeyHeader), state.localKey)) {
            replyError(res, "Local status only.", 403);
        } else {
            const auto current = status.load();
            const bool running = current == State::Running;
            char buffer[256];
            int n = running ? run(TR_BOOK_ABI, TRB_STATUS, 0, buffer, sizeof(buffer), 0, 0) : -1;
            auto doc = MutJsonDoc::object();
            std::string message = !run ? "Модуль отсутствует или несовместим" :
                current == State::Waiting ? "Ожидание дисплея" : "Требуется настройка регистрации и службы SYSTEM";
            if (n > 0 && n <= int(sizeof(buffer))) message.assign(buffer, n);
            doc.root().set("serverStatus", message).set("remoteUnlock", running).set("sessionActive", sessionActive.load());
            reply(res, doc);
        }
        return http::Server::HandlerResponse::Handled;
    });
    std::jthread worker([&](std::stop_token stop) {
        const auto hr = CoInitializeEx(nullptr, COINIT_MULTITHREADED);
        // The console may not have a display yet during early service startup.
        while (!quitting && !stop.stop_requested()) {
            if (status.load() == State::Waiting) {
                auto outputs = displays();
                if (!outputs.empty()) {
                    auto primary = std::find_if(outputs.begin(), outputs.end(), [](const auto& d) { return d.primary; });
                    if (primary != outputs.end()) std::iter_swap(outputs.begin(), primary);
                    if (run(TR_BOOK_ABI, TRB_OPEN, 0, dir.data(), int(dir.size()), int(outputs.size()), 0) == 1) {
                        status = State::Running;
                        pump(run, state, outputs, quitting, stop, sessionActive);
                        break;
                    }
                    status = State::Inactive;
                }
            }
            for (int i = 0; i < 10 && !quitting && !stop.stop_requested(); ++i) Sleep(100);
        }
        if (SUCCEEDED(hr)) CoUninitialize();
        server.stop();
    });
    server.listen_after_bind();
    return true;
}
} // namespace tv::host_detail::book
