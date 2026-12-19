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
