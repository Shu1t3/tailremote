#pragma once
#include "HostInternal.h"

namespace tv::host_detail::book {
bool serveIndependent(HostState&, std::atomic_bool&, std::string*);
}
