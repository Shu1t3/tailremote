#include "BookTray.h"
#include <cstdio>

int main() {
    struct Case { const char* json; const char* label; };
    const Case cases[] = {
        {R"({"serverStatus":"В сети","sessionActive":false})", "Сервер: В сети"},
        {R"({"serverStatus":"Нет связи с сервером"})", "Сервер: Нет связи с сервером"},
        {R"({"serverStatus":"В сети","sessionActive":true})", "Идёт удалённый сеанс"},
        {R"({"connections":1})", "Идёт удалённый сеанс"},
        {R"({"direct":{"enabled":false}})", "Хост запущен. Настройте доступ"},
        {R"({"direct":{"enabled":true,"addresses":[{}],"token":"secret"}})", "Доступ по LAN включён"},
        {R"({"direct":{"enabled":true,"error":"private","addresses":[{}]}})", "LAN недоступен"},
        {R"({"direct":{"enabled":true,"addresses":[]}})", "LAN недоступен"},
        {"{}", "Нет данных о состоянии хоста"},
    };
    for (auto c : cases) {
        auto doc = tv::JsonDoc::parse(c.json);
        if (!doc || trbook::trayStatus(doc.root()) != c.label) {
            std::fprintf(stderr, "Expected tray state: %s\n", c.label);
            return 1;
        }
    }
}
