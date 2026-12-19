// Built in its own directory, deliberately without trbook.dll. CTest may
// still have the real library in its working directory or search path.
#include "BookBridge.h"

int main() {
    static_assert(sizeof(TRBookEvent) == 49176);
    if (trbook::module() || trbook::remote(nullptr)) return 1;
    if (trbook::remote(GetModuleHandleW(nullptr))) return 2;
    if (trbook::call("unused", "server") != "!plugin_missing") return 3;
    return 0;
}
