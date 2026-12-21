#pragma once
#include "media/CapturePolicy.h"
#include "Input.h"
#include "Loopback.h"
#include "RtcMedia.h"
#include <tailrtc.h>
#include <atomic>
#include <chrono>
#include <functional>
#include <memory>
#include <mutex>
#include <optional>
#include <string>
#include <thread>
#include <vector>

namespace tv {
struct Rtc {
    Rtc();
    ~Rtc();
    Rtc(const Rtc&) = delete;
    Rtc& operator=(const Rtc&) = delete;
    void startHevcProbe();
    bool hevcSupported() const { return hevc_.load(std::memory_order_acquire); }
    bool ensureHevcSupported();
private:
    std::atomic_bool hevc_{false};
    std::atomic_bool probeStarted_{false};
    std::thread probeThread_;
};

struct SessionDiag {
    std::string connectionState;
    std::string iceState;
    std::string encoder;
    std::string capture;
    std::string colorConvert;
    std::string error;
    std::string errorCode;
    int width = 0;
    int height = 0;
    int fps = 0;
    int framesEncoded = 0;
    bool hdr = false;
    uint64_t connectedAtMs = 0;
};

class Session {
public:
#ifdef TAILREMOTE_ADDRESS_BOOK
    // Callbacks must be thread-safe and remain valid through tailrtc_destroy.
    struct External {
        tailrtc_transport_t io;
        std::function<bool()> active;
        std::function<void()> started;
        std::function<bool(const uint8_t*, size_t)> validInput;
    };
    bool externalReady();
    bool externalReceive(const uint8_t* data, size_t len);
    bool externalAudio(bool enabled);
    // Called by the host worker, never on a TailRTC I/O thread.
    bool externalTick();
#endif
    Session(Rtc&, Display, int fps, int maxBitrate, bool showCursor = false,
            Input::InputSink inputSink = nullptr, void* inputSinkCtx = nullptr
#ifdef TAILREMOTE_ADDRESS_BOOK
            , std::optional<External> external = std::nullopt
#endif
    );
    ~Session();
    bool valid() const { return transport_ != nullptr; }

    bool updateStream(std::optional<int> fps, std::optional<int> maxBitrate,
                      std::optional<bool> showCursor = std::nullopt, std::string* err = nullptr);
    bool switchDisplay(Display display, std::optional<int> fps, std::optional<int> maxBitrate,
                       std::optional<bool> showCursor = std::nullopt,
                       std::optional<std::string> expectedDisplayId = std::nullopt);
    std::string currentDisplayId() const;
    bool answer(const std::string& offer, const std::string& ip, bool audio,
                std::string& sdpOut, std::string& errOut,
                const std::string& codec = "", const std::string& preferredCodec = "",
                bool direct = false, int hevcLevel = 0, int maxWidth = 0, int maxHeight = 0,
                bool hdr = false);
    std::shared_ptr<StreamStats> stats = std::make_shared<StreamStats>();
    SessionDiag diagnostics() const;
    bool expired() const;
    void displayChanged();
    void sendMessage(const std::string& text);
    void sendBinary(const uint8_t* data, size_t len);
    void sendBinary(const std::vector<uint8_t>& data);

private:
    friend struct SessionBitrateTestAccess;
    static void onConnectedCb(void* ud);
    static void onDisconnectedCb(void* ud);
    static void onRequestKeyframeCb(void* ud);
    static void onTargetBitrateCb(void* ud, uint32_t bps);
    static void onDataChannelOpenCb(void* ud, const char* label);
    static void onDataChannelMessageCb(void* ud, const uint8_t* data, size_t len);

    void closeSession();
    void configureStream(int fps, int maxBitrate);
    void startVideoLocked(VideoCodec codec, H264Profile h264Profile, CaptureFitPolicy fitPolicy, bool hdr = false);
    void syncAudioLocked(bool wantAudio);

    Rtc& rtc_;
    Display display_;
    Input input_;
#ifdef TAILREMOTE_ADDRESS_BOOK
    bool externalActive() const;
    std::optional<External> external_;
    std::atomic_bool started_{false};
    std::optional<H264Profile> pendingProfile_;
    bool pendingAudio_ = false;
#endif
    tailrtc_t* transport_ = nullptr;
    tailrtc_video_codec_t negotiatedCodec_ = TAILRTC_CODEC_H264;
    CaptureFitPolicy fitPolicy_{};
    std::unique_ptr<VideoPipeline> video_;
    Loopback loopback_;

    int fps_, maxBitrate_, startBitrate_;
    std::atomic_bool offered_{false};
    bool rateConfigured_ = false;
    std::string remoteIceUfrag_;
    std::string remoteIcePwd_;
    std::chrono::steady_clock::time_point created_ = std::chrono::steady_clock::now();
    std::atomic_bool connected_{false};
    std::atomic_bool closed_{false};
    std::atomic_bool dcOpen_{false};
    std::atomic<uint64_t> connectedAtMs_{0};
    std::atomic<uint64_t> lastKeyframeReqMs_{0};
    std::atomic<uint64_t> lastSasReqMs_{0};
    std::atomic<uint64_t> peerEventCount_{0};
    bool timerPeriodActive_ = false;
    int maxBitrateLimit_ = 25000000;
    int lastTargetBitrate_ = 4000000;
    bool hasTransportTarget_ = false;
    mutable std::mutex negotiation_;
    std::mutex videoMutex_;
    mutable std::mutex displayIdMutex_;
    mutable std::mutex livenessMutex_;
    mutable ActiveStreamLivenessState liveness_;
    std::string displayId_;
};
} // namespace tv
