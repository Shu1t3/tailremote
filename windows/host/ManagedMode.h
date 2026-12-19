#pragma once
#include <windows.h>
#include <shlobj.h>
#include <string>

namespace tv::host_detail {
// Machine-wide and separate from user-writable TailRemote settings. A service
// and an interactive host must agree even in a build without the plugin.
inline const std::wstring& bookDirectory() {
    static const std::wstring path = [] {
        PWSTR base = nullptr;
        if (FAILED(SHGetKnownFolderPath(FOLDERID_ProgramData, 0, nullptr, &base)) || !base)
            return std::wstring{};
        std::wstring result(base);
        CoTaskMemFree(base);
        return result + L"\\TailRemoteBook";
    }();
    return path;
}
// The original v1 marker is empty. Unknown versions and unreadable
// policies never start either legacy listener, even in an unbundled host.
inline bool independentHost() {
    static const bool independent = [] {
        if (bookDirectory().empty()) return true;
        WIN32_FILE_ATTRIBUTE_DATA attrs{};
        const auto missing = [] {
            const DWORD err = GetLastError();
            return err == ERROR_FILE_NOT_FOUND || err == ERROR_PATH_NOT_FOUND;
        };
        auto path = bookDirectory() + L"\\server-v2";
        if (GetFileAttributesExW(path.c_str(), GetFileExInfoStandard, &attrs) || !missing()) return true;
        path = bookDirectory() + L"\\managed";
        if (!GetFileAttributesExW(path.c_str(), GetFileExInfoStandard, &attrs)) return !missing();
        return attrs.nFileSizeLow != 0 || attrs.nFileSizeHigh != 0 ||
               (attrs.dwFileAttributes & (FILE_ATTRIBUTE_DIRECTORY | FILE_ATTRIBUTE_REPARSE_POINT)) != 0;
    }();
    return independent;
}
inline bool managedHost() {
    static const bool required = [] {
        if (bookDirectory().empty()) return true;
        if (GetFileAttributesW((bookDirectory() + L"\\managed").c_str()) != INVALID_FILE_ATTRIBUTES)
            return true;
        const DWORD error = GetLastError();
        return error != ERROR_FILE_NOT_FOUND && error != ERROR_PATH_NOT_FOUND;
    }();
    return required;
}
} // namespace tv::host_detail
