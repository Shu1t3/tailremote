"""One real H.264 / SCTP exchange against the isolated TailRTC transport lab."""

import argparse
import json
import os
import sys
from playwright.sync_api import sync_playwright


RUN = r"""
async ({mode, duration, lossMs}) => {
  const started = performance.now();
  const elapsed = () => Math.round(performance.now() - started);
  const sleep = ms => new Promise(resolve => setTimeout(resolve, ms));
  const require = (ok, message) => { if (!ok) throw Error(message); };
  async function request(path, body) {
    const response = await fetch(path, {
      method: body === undefined ? "GET" : "POST", body,
      signal: AbortSignal.timeout(20000)
    });
    require(response.ok, path + " HTTP " + response.status);
    return response;
  }
  const config = await (await request("/config?mode=" + mode)).json();
  const relay = mode !== "direct";
  if (relay) require(config.iceTransportPolicy === "relay", "relay policy required");
  const pc = new RTCPeerConnection(config);
  const result = {mode, decodedSamples: 0, changes: 0, sent: 0, acks: 0, lossMs};
  const video = document.createElement("video");
  video.autoplay = video.muted = video.playsInline = true;
  document.body.append(video);
  const canvas = document.createElement("canvas");
  canvas.width = 32;
  canvas.height = 18;
  const ctx = canvas.getContext("2d", {willReadFrequently: true});
  let previous, timer, lastAck = 0, invalidAck = false;
  function sample() {
    ctx.drawImage(video, 0, 0, canvas.width, canvas.height);
    const pixels = ctx.getImageData(0, 0, canvas.width, canvas.height).data;
    if (previous && pixels.some((v, i) => Math.abs(v - previous[i]) > 15)) result.changes++;
    previous = pixels;
    result.decodedSamples++;
    result.firstFrameMs ??= elapsed();
    video.requestVideoFrameCallback(sample);
  }
  video.requestVideoFrameCallback(sample);
  pc.ontrack = e => { video.srcObject = new MediaStream([e.track]); };
  pc.onconnectionstatechange = () => {
    if (pc.connectionState === "connected") result.connectedMs ??= elapsed();
  };
  const iceErrors = new Set();
  pc.onicecandidateerror = e => iceErrors.add(e.errorCode);
  async function waitFor(test, label, limit = 15000) {
    const deadline = elapsed() + limit;
    while (!test()) {
      require(elapsed() < deadline && pc.connectionState !== "failed",
        label + " failed: " + JSON.stringify({...result, state: pc.connectionState,
          ice: pc.iceConnectionState, errors: [...iceErrors]}));
      await sleep(50);
    }
  }
  try {
    const channel = pc.createDataChannel("input");
    const payload = seq => JSON.stringify({seq, x: (seq * 7) % 320, y: (seq * 3) % 180});
    channel.onopen = () => {
      timer = setInterval(() => {
        if (channel.readyState === "open") channel.send(payload(++result.sent));
      }, 100);
    };
    channel.onmessage = e => {
      if (typeof e.data !== "string" || !e.data.startsWith("ack:")) return;
      try {
        const {seq} = JSON.parse(e.data.slice(4));
        require(Number.isInteger(seq) && seq > lastAck && seq <= result.sent &&
          e.data === "ack:" + payload(seq), "ack mismatch");
        lastAck = seq;
        result.acks++;
        result.firstAckMs ??= elapsed();
      } catch { invalidAck = true; }
    };
    const videoRx = pc.addTransceiver("video", {direction: "recvonly"});
    const codecs = RTCRtpReceiver.getCapabilities("video").codecs.filter(
      c => c.mimeType.toLowerCase() === "video/h264" && /packetization-mode=1/.test(c.sdpFmtpLine));
    require(codecs.length, "browser lacks H.264 packetization-mode=1");
    videoRx.setCodecPreferences(codecs);
    await pc.setLocalDescription(await pc.createOffer());
    await waitFor(() => pc.iceGatheringState === "complete", "candidate gathering");
    result.gatherMs = elapsed();
    require(pc.localDescription.sdp.includes("a=candidate:"), "no candidates, ICE errors " + [...iceErrors]);
    const answer = await request("/offer?mode=" + mode, pc.localDescription.sdp);
    // SDP parser errors may include a line containing credentials.
    try {
      await pc.setRemoteDescription({type: "answer", sdp: await answer.text()});
    } catch (error) {
      throw Error("Rejected remote SDP: " + error.name);
    }
    const check = async () => {
      const stats = await pc.getStats();
      const transport = [...stats.values()].find(s => s.type === "transport" && s.selectedCandidatePairId);
      const pair = stats.get(transport?.selectedCandidatePairId);
      require(pair?.state === "succeeded" && pair.nominated, "no nominated ICE pair");
      const local = stats.get(pair.localCandidateId);
      const remote = stats.get(pair.remoteCandidateId);
      result.pair = [local.candidateType, remote.candidateType];
      result.relayProtocol = local.relayProtocol || null;
      require(result.pair.every(t => t === (relay ? "relay" : "host")), "unexpected ICE path: " + result.pair);
      if (relay) require(result.relayProtocol === mode, "unexpected TURN transport " + result.relayProtocol);
      const stream = [...stats.values()].find(s => s.type === "inbound-rtp" && s.kind === "video");
      require(stream?.framesDecoded > 0 && stats.get(stream.codecId)?.mimeType.toLowerCase() === "video/h264",
              "missing decoded H.264");
      Object.assign(result, {framesDecoded: stream.framesDecoded, bytesReceived: pair.bytesReceived,
        bytesSent: pair.bytesSent, videoBytes: stream.bytesReceived, packetsLost: stream.packetsLost});
      require(pair.bytesReceived > 0 && pair.bytesSent > 0 && !invalidAck, "invalid traffic or input echo");
    };
    await waitFor(() => result.changes >= 2 && result.acks >= 2, "initial video + input");
    await check();
    if (lossMs) {
      await request("/loss?ms=" + lossMs, "");
      await sleep(lossMs);
    }
    const before = elapsed(), changes = result.changes, sent = result.sent;
    await waitFor(() => result.changes >= changes + 2 && lastAck > sent, "live video + input after initial samples");
    if (lossMs) result.recoveryMs = elapsed() - before;
    await sleep(duration * 1000);
    const finalChanges = result.changes, finalSent = result.sent;
    await waitFor(() => result.changes > finalChanges && lastAck > finalSent, "final video + input", 3000);
    await check();
    require(pc.connectionState === "connected" && channel.readyState === "open", "premature disconnect");
    result.host = await (await request("/stats")).json();
    require(result.host.protocol === mode && result.host.tx > 0 && result.host.rx > 0,
            "unexpected host path: " + JSON.stringify(result.host));
    require((result.host.dropped > 0) === (lossMs > 0), "loss injection mismatch");
    result.elapsedMs = elapsed();
    return result;
  } finally {
    clearInterval(timer);
    pc.close();
  }
}
"""


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("url")
    parser.add_argument("mode", choices=("direct", "udp", "tcp", "tls"))
    parser.add_argument("--duration", type=float, default=3)
    parser.add_argument("--loss-ms", type=int, default=0)
    args = parser.parse_args()
    if not (0 <= args.duration <= 45 and 0 <= args.loss_ms <= 5000):
        parser.error("duration must be 0..45 and loss-ms 0..5000")
    base = args.url.rstrip("/")
    with sync_playwright() as pw:
        binary = os.getenv("CHROME_BIN")
        browser = pw.chromium.launch(
            executable_path=binary, channel="chrome" if sys.platform == "darwin" and not binary else None,
            args=["--disable-features=WebRtcHideLocalIpsWithMdns", "--disable-background-networking"],
        )
        try:
            page = browser.new_page()
            page.goto(base + "/", timeout=10000)
            result = page.evaluate(RUN, {"mode": args.mode, "duration": args.duration, "lossMs": args.loss_ms})
        finally:
            failed = sys.exc_info()[0] is not None
            try:
                response = pw.request.new_context().post(base + "/stop", timeout=5000)
                if not response.ok:
                    raise RuntimeError(f"session cleanup failed: HTTP {response.status}")
            except Exception:
                if not failed:
                    raise
                print("Session cleanup failed after browser error", file=sys.stderr)
            finally:
                browser.close()
        print(json.dumps(result, sort_keys=True))


if __name__ == "__main__":
    main()
