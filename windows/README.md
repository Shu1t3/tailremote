# Windows host

Install the x64 MSI. It installs the TailRemote service under LocalSystem. After an interactive installation, look for the TailRemote icon in the notification area, including hidden icons. Hover for host status or click to open the panel. You can also open TailRemote from the Start menu. Silent installation starts only the services. To register, choose **Сервер** → **Добавить этот ПК**. Confirm the administrator prompt, paste a one-time invitation link from the portal, check the server address and set a six-digit PIN. Verify the PIN in a browser and confirm remote control on the PC. The address book then shows the device ID and status.

For an unmanaged computer, choose **LAN** and turn on sharing explicitly. LAN is off on a clean installation and when upgrading from a release that did not record explicit consent. The stored port and token are preserved. A managed or partially registered host does not open the LAN listener. Use **Настроить сервер…** to resume enrollment.

## Command-line build

Use PowerShell, CMake 3.24+, Visual Studio 2022 C++ Build Tools with the target architecture and a recent Windows 10/11 SDK. The IDE is optional. The build script verifies downloaded SDKs and headers and writes intermediate files under LocalAppData/TailRemoteBuild.

```powershell
.\windows\build.ps1 -Architecture x64 -AddressBook
```

The address book requires Go 1.26 and MinGW-w64 GCC x64 for the native DLL. Hardware encoding uses Windows Media Foundation. Media transport uses the in-tree C TailRTC core. Omit `-AddressBook` only for LAN-only compatibility tests.

The host advertises hardware H.265 (HEVC Main Level 5.2) alongside H.264 when a low-latency hardware HEVC encoder is verified at startup, and selects the requested or preferred codec at session startup. It samples encoders available on the capture adapter, tests other adapters when the local choices miss the frame deadline, and falls back to H.264 (with software Media Foundation as last resort) when hardware HEVC is unavailable. The browser can receive WASAPI loopback audio via TailOpus (in-tree RFC 6716 CELT encoder). Encoder availability depends on the GPU driver and installed media components. Windows N editions require the appropriate media components. Desktop Duplication provides the main capture path. The optional monitor/window capture fallback uses Windows Graphics Capture interop available from Windows 10 version 1903. In Display, choose a supported physical resolution or match the viewer's pixel dimensions. Windows keeps the current DPI scaling. Restore returns to the original mode, and closing the last viewer restores temporary changes after a three-second grace period. Virtual displays are supported via 1-click guided installation of the open-source Windows Virtual Display Driver (with Cloudflare R2 mirror and SHA-256 verification).

## Tests

Pass `-UnitTests` (or `-Tests`) when building to compile the Windows CTest unit test suite, then run `ctest` from the build directory:

```powershell
.\windows\build.ps1 -Architecture x64 -AddressBook -UnitTests
ctest --test-dir "$env:LOCALAPPDATA\TailRemoteBuild\build-x64" -C Release --output-on-failure
```

Pass `-HttpTests` to build `tailremote-http-test.exe` for the raw TCP HTTP contract suite in `tests/windows/test_http_contract.py`.

To run the native Win32 panel UI smoke test in an interactive Windows session, run `tests/gui/windows_ui_smoke.ps1`.
