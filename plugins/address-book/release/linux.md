# Пилот Linux

> Для текущей версии используйте [установку и обновления форка](fork.md). Ниже сохранены сведения о предыдущих пилотах и переносе данных.


Архив содержит хост, панель, веб-клиент, библиотеку книги и утилиту управления. Требуются совместимые glibc, OpenSSL 3, GTK 3, PipeWire и Wayland, для рабочего стола Hyprland и поддерживаемый видеокодер. Для управляемого доступа нужен Tailscale с HTTPS. Для сохранения сеанса панели нужны Secret Service и libsecret-tools. Для проверки зависимостей доверенной сборки используйте `ldd ./tailremote-host` и `ldd ./libtrbook.so`.

Для упаковки выполните в корне исходников на машине целевой архитектуры после сборки с `-DTAILREMOTE_ADDRESS_BOOK=ON`

```sh
plugins/address-book/release/linux.sh "$PWD/build/linux-book" "$PWD/dist/book"
```

Получите архив и контрольную сумму из доверенного источника. Пример для arm64, на x86_64 замените arm64 на amd64. Распакуйте в новый каталог без прав записи для других пользователей.

```sh
sha256sum -c tailremote-book-linux-arm64.tar.gz.sha256
mkdir pilot-new
tar -xzf tailremote-book-linux-arm64.tar.gz -C pilot-new
cd pilot-new/tailremote-book-linux-arm64
sha256sum -c SHA256SUMS
./tailremote --version
./tailremote --help
```

Запускайте `./tailremote up` через поставляемый сценарий. Он задаёт путь к ресурсам независимо от рабочего каталога. В другом терминале запустите `./tailremote book`. Для службы пользователя задайте абсолютный путь к сценарию с аргументом `up`. Регистрацию и включение выполняйте через `./trbook-admin` при остановленном хосте по инструкции в `plugins/address-book/native/README.md`.

Для обновления остановите хост и панель. Сохраните прежний каталог программы и защищённую копию `${XDG_CONFIG_HOME:-$HOME/.config}/tailremote`. Используйте прежнюю учётную запись и каталог настроек. Смените путь запуска на новую сборку. Проверьте прежний ID, вход с PIN, отказ при прямом LAN и работу панели. При сбое остановите программу и верните прежний комплект с поддержкой обязательного контроля. Не удаляйте `address-book-host/managed`, не восстанавливайте отозванные ключи и не переходите на версию без проверки признака управления.

## Подписанные обновления форка

В сборке с плагином штатное скачивание и установка обновлений апстрима отключены. Для обновлений нужны пользовательский systemd, Python 3.12+, GNU coreutils и файловая система с поддержкой renameat2(RENAME_EXCHANGE). В примере комплект размещён в `~/.local/opt/tailremote`, включая все его файлы, без символьных ссылок. Каталог программы и родительский каталог должны принадлежать пользователю и запрещать запись группе и остальным. Служба пользователя `tailremote-host.service` должна быть активна и запускать `%h/.local/opt/tailremote/tailremote up` на стандартном порту 7442 с тем же каталогом настроек, что и обновлятор.

Один раз для первого пилота с номером 1 выполните из каталога проверенной программы. Вместо пути к ключу подставьте путь к открытому ключу издателя, полученному по доверенному каналу. Не сбрасывайте счётчик при повторной установке.

```sh
u="$HOME/.local/share/tailremote-updater"
install -d -m 700 "$u" "$u/state"
install -m 700 trbook-update apply-linux.sh "$u/"
install -m 600 /absolute/public.key "$u/public.key"
(umask 077; set -C; printf 1 > "$u/state/sequence")
```

В `~/.config/systemd/user/tailremote-update.service` сохраните следующий текст, заменив адрес манифеста на адрес издателя для своей архитектуры.

```ini
[Unit]
Description=Обновление TailRemote

[Service]
Type=oneshot
TimeoutStartSec=15min
ExecStart=%h/.local/share/tailremote-updater/trbook-update apply https://book.example.ts.net/updates/linux-arm64.json %h/.local/share/tailremote-updater/public.key %h/.local/share/tailremote-updater/state %h/.local/opt/tailremote
```

В `~/.config/systemd/user/tailremote-update.timer` задайте время обслуживания. При обновлении соединения прерываются. Заранее закройте панели.

```ini
[Timer]
OnCalendar=*-*-* 04:00:00

[Install]
WantedBy=timers.target
```

Выполните `systemctl --user daemon-reload` и `systemctl --user enable --now tailremote-update.timer`. Для отключения расписания используйте `systemctl --user disable --now tailremote-update.timer`. События доступны через `journalctl --user -u tailremote-update.service`. При неудачном старте новая версия заменяется предыдущей. Если замену нельзя выполнить безопасно, проверьте журнал и путь сохранённого комплекта. При ручном восстановлении не уменьшайте счётчик. Запускайте обновление только через `trbook-update`. Вспомогательный сценарий сам подпись не проверяет.

Для проверки установки и отката в одноразовом контейнере Docker без активной службы запустите `plugins/address-book/release/test-linux.sh /absolute/tailremote-book-linux-arm64.tar.gz`. Тест подменяет systemd, использует настоящий исполняемый файл и изолированные настройки.
