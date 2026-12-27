#include "PanelState.h"
#include "BookBridge.h"
#include "ManagedMode.h"
#include "BookPanelIds.h"
#include <atomic>
#include <ctime>
#include <cwchar>

namespace panel_ui {
bool openAdministration(HWND owner) {
    std::wstring path(32768, L'\0');
    DWORD n = GetModuleFileNameW(nullptr, path.data(), DWORD(path.size()));
    if (!n || n >= path.size()) return false;
    path.resize(n);
    auto sep = path.rfind(L'\\');
    if (sep == path.npos) return false;
    path.resize(sep + 1);
    auto exe = path + L"trbook-settings.exe";
    if ((INT_PTR)ShellExecuteW(owner, L"runas", exe.c_str(), L"gui", path.c_str(), SW_SHOWNORMAL) > 32) return true;
    if (GetLastError() != ERROR_CANCELLED)
        MessageBoxW(owner, L"Не удалось запустить trbook-settings.exe из каталога TailRemote.", L"TailRemote", MB_ICONERROR);
    return false;
}

namespace {
struct Row {
    std::string id;
    std::wstring url;
};
struct Operation {
    std::string result;
    std::atomic_bool ready{false};
};

std::wstring statusText(const std::string& code) {
    if (code == "online") return L"есть связь";
    if (code == "offline") return L"нет связи";
    if (code == "control_disabled") return L"управление выключено";
    if (code == "pin_required") return L"нужен PIN";
    if (code == "pending") return L"требует подтверждения";
    if (code == "revoked") return L"отозван";
    return L"статус неизвестен";
}

struct Book {
    HWND h{};
    bool independent = !panel::isIsolated() && (tv::host_detail::independentHost() || tv::host_detail::managedHost());
    std::shared_ptr<Operation> hostStatus;
    void refreshHost() {
        if (!independent) {
            SetDlgItemTextW(h, BOOK_HOST_STATE, L"Для подключения по ID настройте службу.");
            return;
        }
        if (hostStatus) return;
        hostStatus = std::make_shared<Operation>();
        std::thread([pending = hostStatus] {
            auto doc = panel::fetchHostUpdateState();
            if (doc) pending->result = doc->root().str("serverStatus");
            pending->ready = true;
        }).detach();
    }
    void completeHost() {
        if (!hostStatus || !hostStatus->ready) return;
        SetDlgItemTextW(h, BOOK_HOST_STATE, hostStatus->result.empty()
            ? L"Служба недоступна или требует обновления." : wide(hostStatus->result).c_str());
        hostStatus.reset();
    }
    std::string dir, server;
    std::vector<Peer> discovered;
    std::vector<Row> rows;
    std::shared_ptr<Operation> work;
    bool offline = true, refilter = false, signingIn = false;
    HWND item(int id) const { return GetDlgItem(h, id); }
    std::string text(int id) const { return tv::i18n::toUtf8(getText(item(id))); }
    int selected() const { return int(SendDlgItemMessageW(h, BOOK_LIST, LB_GETCURSEL, 0, 0)); }
    void message(const std::wstring& msg) { SetDlgItemTextW(h, BOOK_MESSAGE, msg.c_str()); }
    void buttons() {
        int i = selected();
        const bool sameServer = !server.empty() && text(BOOK_SERVER) == server;
        bool row = !work && sameServer && i >= 0 && size_t(i) < rows.size();
        EnableWindow(item(BOOK_OPEN), row && !rows[i].url.empty());
        EnableWindow(item(BOOK_STAR), row && !offline);
        EnableWindow(item(BOOK_ADD), !work && sameServer && !offline && !discovered.empty());
        EnableWindow(item(BOOK_PORTAL), !work && sameServer);
        EnableWindow(item(BOOK_SERVER), !signingIn);
        EnableWindow(item(BOOK_SECRET), !signingIn);
        for (auto id : {BOOK_SIGNIN, BOOK_SIGNOUT, BOOK_REFRESH})
            EnableWindow(item(id), !work);
    }
    void request(const char* op, std::string a = {}, std::string b = {}) {
        if (work) { refilter = true; return; }
        signingIn = std::string_view(op) == "login";
        auto query = text(BOOK_SEARCH);
        bool stars = IsDlgButtonChecked(h, BOOK_FAVORITES) == BST_CHECKED;
        work = std::make_shared<Operation>();
        buttons();
        message(L"Обновление…");
        std::thread([pending = work, path = dir, op, a = std::move(a), b = std::move(b), query, stars]() mutable {
            std::string result = "OK";
            const std::string action(op);
            if (action != "list" && action != "filter")
                result = trbook::call(path, op, a, b);
            if (action == "login") SecureZeroMemory(b.data(), b.size());
            if (result == "OK" && action != "logout")
                result = trbook::call(path, action == "filter" || action == "favorite" ? "filter" : "list2",
                                      query, stars ? "1" : "");
            pending->result = std::move(result);
            pending->ready = true;
        }).detach();
    }
    void complete() {
        if (!work || !work->ready) return;
        auto raw = std::move(work->result);
        work.reset();
        const bool loggedIn = signingIn;
        signingIn = false;
        auto i = selected();
        auto previous = i >= 0 && size_t(i) < rows.size() ? rows[i].id : "";
        auto list = item(BOOK_LIST);
        SendMessageW(list, LB_RESETCONTENT, 0, 0);
        rows.clear();
        offline = true;
        server.clear();
        auto doc = tv::JsonDoc::parse(raw);
        if (!doc || !doc.root()["entries"].isArray()) {
            if (raw == "OK") message(L"Вы вышли из книги.");
            else if (raw == "!login_required" || raw == "!unauthorized") message(L"Проверьте адрес и пароль сервера.");
            else if (raw == "!plugin_missing") message(L"Установите trbook.dll рядом с TailRemote.exe и перезапустите панель.");
            else if (raw == "!invalid_address") message(L"Укажите HTTPS-адрес сервера без пути и параметров.");
            else if (raw == "!unavailable") message(L"Нет связи с сервером и доступной копии книги.");
            else message(L"Книга недоступна. " + wide(raw.starts_with("!") ? raw.substr(1) : "invalid_response"));
            refilter = false;
            buttons();
            return;
        }
        auto root = doc.root();
        offline = root.boolean("offline", true);
        server = root.str("server");
        if (loggedIn) SetDlgItemTextW(h, BOOK_SERVER, wide(server).c_str());
        SendMessageW(list, WM_SETREDRAW, FALSE, 0);
        root["entries"].forEachArray([&](tv::JsonVal row) {
            std::wstring title = row.boolean("favorite") ? L"★  " : L"    ";
            if (!row.str("folder").empty()) title += wide(row.str("folder")) + L" / ";
            title += wide(row.str("name")) + L"   ·   " + (offline ? L"кеш" : statusText(row.str("status")));
            auto url = wide(row.str("url"));
            auto address = wide(row.str("address"));
            if (!address.empty()) title += L"   ·   " + address;
            auto index = SendMessageW(list, LB_ADDSTRING, 0, reinterpret_cast<LPARAM>(title.c_str()));
            if (index < 0) return;
            rows.push_back({row.str("id"), url});
            if (previous == rows.back().id) SendMessageW(list, LB_SETCURSEL, index, 0);
        });
        SendMessageW(list, LB_SETHORIZONTALEXTENT, px(1200), 0);
        SendMessageW(list, WM_SETREDRAW, TRUE, 0);
        InvalidateRect(list, nullptr, TRUE);
        auto stamp = root.i64("updated");
        time_t instant = time_t(stamp);
        std::tm localTime{};
        wchar_t when[48]{};
        if (localtime_s(&localTime, &instant) == 0)
            std::wcsftime(when, 48, L"%d.%m.%Y %H:%M", &localTime);
        message(std::wstring(offline ? L"Нет связи · сохранённая копия " : L"Обновлено ") +
                when + L" · записей " + std::to_wstring(rows.size()));
        buttons();
        if (refilter) { refilter = false; request("filter"); }
    }
    void command(int id, int event) {
        if (id == BOOK_ADMIN) {
            if (openAdministration(h)) {
                // A new panel must latch the mode after the service restarts.
                EndDialog(h, 0);
                if (window) PostMessageW(window, WM_CLOSE, 0, 0);
            }
            return;
        }
        if (id == BOOK_SERVER && event == EN_CHANGE) { buttons(); return; }
        if (id == BOOK_SEARCH && event == EN_CHANGE) { SetTimer(h, 3, 240, nullptr); return; }
        if (id == BOOK_FAVORITES) { request("filter"); return; }
        if (work) return;
        int i = selected();
        if (id == BOOK_LIST && event == LBN_DBLCLK) id = BOOK_OPEN;
        if (id == BOOK_LIST) buttons();
        if (id == BOOK_SIGNIN) {
            request("login", text(BOOK_SERVER), text(BOOK_SECRET));
            SetDlgItemTextW(h, BOOK_SECRET, L"");
        }
        if (id == BOOK_SIGNOUT) request("logout");
        if (id == BOOK_REFRESH) request("list");
        if (text(BOOK_SERVER) != server) return;
        if (id == BOOK_PORTAL && server.starts_with("https://")) openUrl(wide(server));
        if (id == BOOK_ADD && !offline) {
            auto k = SendDlgItemMessageW(h, BOOK_PEERS, CB_GETCURSEL, 0, 0);
            if (k >= 0 && size_t(k) < discovered.size())
                request("add", tv::i18n::toUtf8(discovered[k].name), tv::i18n::toUtf8(discovered[k].url));
        }
        if (i < 0 || size_t(i) >= rows.size()) return;
        if (id == BOOK_STAR && !offline) request("favorite", rows[i].id);
        if (id == BOOK_OPEN && !rows[i].url.empty()) openUrl(rows[i].url, true);
    }
};

INT_PTR CALLBACK dialogProc(HWND h, UINT msg, WPARAM w, LPARAM l) {
    auto book = reinterpret_cast<Book*>(GetWindowLongPtrW(h, DWLP_USER));
    if (msg == WM_INITDIALOG) {
        book = reinterpret_cast<Book*>(l);
        SetWindowLongPtrW(h, DWLP_USER, l);
        book->h = h;
        if (book->independent) {
            for (auto id : {BOOK_PEERS, BOOK_ADD, BOOK_DISCOVERY}) ShowWindow(book->item(id), SW_HIDE);
        } else ShowWindow(book->item(BOOK_GUIDE), SW_HIDE);
        book->refreshHost();
        SetTimer(h, 4, 4000, nullptr);
        for (const auto& peer : peers) {
            if (peer.url.empty()) continue;
            auto title = peer.name + L"  " + peer.url;
            if (SendDlgItemMessageW(h, BOOK_PEERS, CB_ADDSTRING, 0, reinterpret_cast<LPARAM>(title.c_str())) >= 0)
                book->discovered.push_back(peer);
        }
        SendDlgItemMessageW(h, BOOK_PEERS, CB_SETCURSEL, 0, 0);
        auto server = trbook::call(book->dir, "server");
        if (!server.starts_with("!")) SetDlgItemTextW(h, BOOK_SERVER, wide(server).c_str());
        SetTimer(h, 1, 100, nullptr);
        SetTimer(h, 2, 15000, nullptr);
        book->request("list");
        return TRUE;
    }
    if (!book) return FALSE;
    if (msg == WM_CLOSE || (msg == WM_COMMAND && LOWORD(w) == IDCANCEL)) {
        EndDialog(h, 0);
        return TRUE;
    }
    if (msg == WM_TIMER) {
        if (w == 1) { book->complete(); book->completeHost(); }
        if (w == 4) book->refreshHost();
        if (w == 2 && !book->work && !book->server.empty())
            book->request("list");
        if (w == 3) { KillTimer(h, 3); book->request("filter"); }
        return TRUE;
    }
    if (msg != WM_COMMAND) return FALSE;
    book->command(LOWORD(w), HIWORD(w));
    return TRUE;
}
} // namespace

void showBook() {
    Book book;
    PWSTR dir = nullptr;
    if (FAILED(SHGetKnownFolderPath(FOLDERID_LocalAppData, 0, nullptr, &dir)) || !dir) return;
    book.dir = tv::i18n::toUtf8(std::wstring(dir) + L"\\TailRemoteBook\\Panel");
    CoTaskMemFree(dir);
    DialogBoxParamW(GetModuleHandleW(nullptr), MAKEINTRESOURCEW(BOOK_DIALOG), window,
                    dialogProc, reinterpret_cast<LPARAM>(&book));
}
} // namespace panel_ui
