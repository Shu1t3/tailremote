import AppKit
import SwiftUI

@MainActor
public final class BookPanel: NSObject {
    private let model: BookModel
    private let show: (Bool) -> Void
    private let opener: (URL, String) -> Void
    private var polling: Task<Void, Never>?

    public init(profile: URL, show: @escaping (Bool) -> Void, open: @escaping (URL, String) -> Void) {
        model = BookModel(profile: profile)
        self.show = show
        opener = open
    }

    private lazy var selectorControl = NSSegmentedControl(labels: ["В сети", "Книга"], trackingMode: .selectOne,
                                                          target: self, action: #selector(select))
    public var control: NSView {
        selectorControl.selectedSegment = 0
        return selectorControl
    }

    public private(set) lazy var view: NSView = {
        let host = NSHostingView(rootView: BookContents(model: model, open: opener))
        host.translatesAutoresizingMaskIntoConstraints = false
        host.heightAnchor.constraint(equalToConstant: 330).isActive = true
        host.isHidden = true
        return host
    }()

    @objc private func select() {
        let enabled = selectorControl.selectedSegment == 1
        view.isHidden = !enabled
        show(enabled)
        polling?.cancel()
        if enabled {
            model.restore()
            polling = Task { [weak self, model] in
                while !Task.isCancelled, self != nil {
                    if self?.view.window?.isVisible == true { await model.refresh() }
                    do { try await Task.sleep(for: .seconds(5)) } catch { return }
                }
            }
        }
    }

    public func menu(name: String, url: URL?) -> NSMenu? {
        guard let url else { return nil }
        let menu = NSMenu()
        let item = menu.addItem(withTitle: "Добавить в книгу…", action: #selector(prepare(_:)), keyEquivalent: "")
        item.target = self
        item.representedObject = (name, url)
        return menu
    }

    @objc private func prepare(_ item: NSMenuItem) {
        model.pending = item.representedObject as? (String, URL)
        selectorControl.selectedSegment = 1
        select()
    }
}

@MainActor
private struct BookContents: View {
    @ObservedObject var model: BookModel
    let open: (URL, String) -> Void
    var body: some View {
        VStack(alignment: .leading, spacing: 10) {
            if model.session == nil {
                Text("Адресная книга").font(.headline)
                Text("Войдите на сервер для просмотра общей книги.").foregroundStyle(.secondary)
                Group {
                    TextField("https://book.example.ts.net", text: $model.server)
                    SecureField("Пароль или PIN сервера", text: $model.secret).onSubmit(login)
                    HStack {
                        Toggle("Сохранять копию на этом Mac", isOn: $model.cacheEnabled)
                        Spacer()
                        Button("Войти", action: login).buttonStyle(.borderedProminent).disabled(model.secret.isEmpty)
                        if model.busy { ProgressView().controlSize(.small) }
                    }
                }.disabled(model.busy)
                Spacer()
            } else {
                toolbar
                if let (name, url) = model.pending {
                    HStack {
                        Text(name + " · " + (url.host ?? "")).lineLimit(1).truncationMode(.middle)
                        Spacer()
                        Button("Добавить") { Task { await model.refresh(add: true) } }
                            .disabled(!model.online || model.busy)
                        Button("Отмена") { model.pending = nil }
                    }
                }
                listing
                if model.snapshot.cursor != nil {
                    Text((model.online ? "Обновлено " : "Копия для чтения · ") +
                         model.snapshot.updated.formatted(date: .abbreviated, time: .shortened))
                        .font(.caption).foregroundStyle(.secondary)
                }
            }
            if !model.message.isEmpty { Text(model.message).font(.caption).foregroundStyle(.orange) }
        }
        .padding(12)
        .background(.background, in: RoundedRectangle(cornerRadius: 12))
    }

    private func login() {
        guard !model.secret.isEmpty, !model.busy else { return }
        let value = model.secret
        model.secret = ""
        Task { await model.login(secret: value) }
    }

    private var toolbar: some View {
        VStack(spacing: 8) {
            HStack {
                Text(model.server).font(.caption).lineLimit(1).truncationMode(.middle)
                Spacer()
                if model.busy { ProgressView().controlSize(.small) }
                Button { Task { await model.refresh() } } label: { Image(systemName: "arrow.clockwise") }
                    .disabled(model.busy).help("Обновить")
                Menu("Настройки") {
                    Button("Редактировать в портале") {
                        if let url = URL(string: model.server) { NSWorkspace.shared.open(url) }
                    }.disabled(!model.online)
                    Toggle("Сохранять копию на этом Mac", isOn: $model.cacheEnabled)
                    Divider()
                    Button("Выйти", action: model.logout)
                }.fixedSize()
            }
            HStack {
                TextField("Имя, адрес или тег", text: $model.query).textFieldStyle(.roundedBorder)
                Button { model.starred.toggle() } label: { Image(systemName: model.starred ? "star.fill" : "star") }
                    .help("Только избранное")
            }
            if !model.folder.isEmpty {
                HStack {
                    Button("Все папки") { model.folder = "" }
                    Text(model.snapshot.path(model.folder).map(\.name).joined(separator: " / "))
                        .lineLimit(1).truncationMode(.head)
                    Spacer()
                }
            }
        }
    }

    private var listing: some View {
        let directories = model.filteredFolders
        let entries = model.filteredEntries
        return ScrollView {
            LazyVStack(alignment: .leading, spacing: 10) {
                if entries.isEmpty && directories.isEmpty {
                    Text(model.snapshot.cursor == nil ? "Нет данных" : "Нет записей").foregroundStyle(.secondary)
                }
                ForEach(directories) { dir in
                    Button { model.folder = dir.id } label: { Label(dir.name, systemImage: "folder").lineLimit(1) }
                        .buttonStyle(.plain)
                }
                ForEach(entries) { item in row(item) }
            }
        }
    }

    private func row(_ item: BookEntry) -> some View {
        let url = model.snapshot.destination(item)
        return HStack {
            Button { model.favorite(item.id) } label: {
                Image(systemName: model.stars.contains(item.id) ? "star.fill" : "star")
            }.buttonStyle(.plain).disabled(!model.online)
            VStack(alignment: .leading) {
                Text(item.name).fontWeight(.medium)
                Text("\(item.host):\(String(item.port)) · " + state(item)).font(.caption).foregroundStyle(.secondary)
            }.lineLimit(1).truncationMode(.middle)
            Spacer()
            Button("Открыть") {
                if let url { open(url, item.name) }
            }.disabled(!model.online || url == nil)
        }
    }

    private func state(_ item: BookEntry) -> String {
        guard let id = item.deviceId else { return "Закладка" }
        guard model.online, let device = model.snapshot.devices[id] else { return "Статус неизвестен" }
        if device.revoked { return "Регистрация отозвана" }
        if !device.pinSet { return "Ожидает PIN" }
        if device.pendingHost != nil { return "Адрес на проверке" }
        return device.online ? "Есть связь с сервером" : "Нет связи с сервером"
    }
}
