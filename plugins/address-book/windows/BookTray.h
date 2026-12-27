#pragma once

#include "Json.h"
#include <string>

namespace trbook {
// Only display host state. Never copy a share URL, token or error detail.
inline std::string trayStatus(tv::JsonVal root) {
    if (root.boolean("sessionActive") || root.i32("connections") > 0)
        return "Идёт удалённый сеанс";
    if (auto server = root.str("serverStatus"); !server.empty())
        return "Сервер: " + server;
    auto direct = root["direct"];
    if (!direct["enabled"].isBool()) return "Нет данных о состоянии хоста";
    if (!direct.boolean("enabled")) return "Хост запущен. Настройте доступ";
    if (!direct.str("error").empty() || !direct.boolean("listening", true) ||
        direct["addresses"].size() == 0) return "LAN недоступен";
    return "Доступ по LAN включён";
}
} // namespace trbook
