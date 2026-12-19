#pragma once
#include "../native/book.h"
#include "../native/remote.h"
#include <windows.h>
#include <string>

namespace trbook {
// The Go runtime stays loaded for process lifetime. Never search CWD or PATH.
inline HMODULE module() {
    static const auto dll = []() -> HMODULE {
        std::wstring path(32768, L'\0');
        auto length = GetModuleFileNameW(nullptr, path.data(), DWORD(path.size()));
        if (!length || length >= path.size()) return nullptr;
        path.resize(length);
        auto sep = path.rfind(L'\\');
        if (sep == path.npos) return nullptr;
        path.resize(sep + 1);
        path += L"trbook.dll";
        return LoadLibraryExW(path.c_str(), nullptr, LOAD_LIBRARY_SEARCH_DLL_LOAD_DIR | LOAD_LIBRARY_SEARCH_SYSTEM32);
    }();
    return dll;
}
inline TRBookRemoteFn remote(HMODULE dll) {
    auto run = dll ? reinterpret_cast<TRBookRemoteFn>(GetProcAddress(dll, "TRBookRemote")) : nullptr;
    if (!run || run(TR_BOOK_ABI, TRB_VERSION, 0, nullptr, 0, 0, 0) != sizeof(TRBookEvent)) return nullptr;
    return run;
}
inline std::string call(const std::string& dir, const char* op, const std::string& a = {},
                        const std::string& b = {}, const std::string& c = {}, const std::string& d = {}) {
    if (dir.empty()) return "!storage";
    for (auto arg : {&a, &b, &c, &d})
        if (arg->find('\0') != std::string::npos) return "!invalid";
    const auto dll = module();
    static auto run = dll ? reinterpret_cast<TRBookFn>(GetProcAddress(dll, "TRBook")) : nullptr;
    static auto release = dll ? reinterpret_cast<TRBookFreeFn>(GetProcAddress(dll, "TRBookFree")) : nullptr;
    if (!run || !release) return "!plugin_missing";
    auto result = run(op, dir.c_str(), a.c_str(), b.c_str(), c.c_str(), d.c_str());
    if (!result) return "!plugin_error";
    std::string output(result);
    release(result);
    return output;
}
} // namespace trbook
