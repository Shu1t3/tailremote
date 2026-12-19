// Transfers and clipboard synchronization are not part of signaling v1.
export function installTransfer() {
  return {resetSession() {}, handleRemoteMessage() {}, showToast() {}};
}
