<div align="center">

<br />

<img src="docs/assets/logo.png" width="88" height="88" alt="TailRemote" />

# TailRemote

**Форк Shu1t3** · [Сервер и адресная книга](plugins/address-book/README.md) · [Пилотные сборки и подписанные обновления](plugins/address-book/release/README.md)

Ссылки на готовые установщики ниже ведут к основному проекту. Для серверного режима используйте пакеты форка с плагином.

**Самый быстрый удалённый рабочий стол. Нативный хост размером 0,5 МБ для macOS, Windows и Linux. Подключение через Tailscale или локальную сеть.**

**[Нативные приложения для iPad, Android, компьютеров и Steam Deck (через Steam) · Присоединиться к TestFlight →](https://tailremote.com/apps)**

**[Сайт](https://tailremote.com)** &nbsp;·&nbsp; **[Документация](https://tailremote.com/docs)** &nbsp;·&nbsp; **[Первое место в тестах](https://tailremote.com/blog/fastest-remote-desktop-benchmark)** &nbsp;·&nbsp; **[Тесты на Mac](https://tailremote.com/blog/best-remote-desktop-for-mac-benchmark)** &nbsp;·&nbsp; **[Поддержать проект](https://buymeacoffee.com/lewisorton)**

<sub>
<b>Русский</b> · <a href="https://github.com/LewisOrton/tailremote/blob/main/README.md">English</a> ·
<a href="docs/i18n/README.zh-CN.md">简体中文</a> ·
<a href="docs/i18n/README.zh-TW.md">繁體中文</a> ·
<a href="docs/i18n/README.ja.md">日本語</a> ·
<a href="docs/i18n/README.ko.md">한국어</a> ·
<a href="docs/i18n/README.de.md">Deutsch</a> ·
<a href="docs/i18n/README.fr.md">Français</a> ·
<a href="docs/i18n/README.es.md">Español</a> ·
<a href="docs/i18n/README.pt.md">Português</a>
</sub>

<br /><br />

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/hero-dark.svg" />
  <source media="(prefers-color-scheme: light)" srcset="docs/assets/hero-light.svg" />
  <img src="docs/assets/hero-dark.svg" width="900" alt="TailRemote — нативный хост для macOS, Windows и Linux (Wayland) размером менее 0,5 МБ. Передаёт видео HEVC с аппаратным кодированием до 120 кадров/с напрямую в браузер по WebRTC через Tailscale или локальную сеть." />
</picture>

</div>

<br />

> Современные браузеры уже умеют аппаратно декодировать HEVC по WebRTC. Ваши устройства уже соединены зашифрованным туннелем WireGuard. Почему же для удалённого доступа по-прежнему нужны клиенты на Electron весом 100 МБ, облачные аккаунты и сторонние ретрансляторы?
>
> **Для подключения достаточно нативного хоста TailRemote размером 0,5 МБ.** Установите его на macOS, Windows или Linux (Wayland). Откройте ссылку или отсканируйте QR-код на компьютере, iPad или телефоне. Изображение с экрана передаётся напрямую с частотой до 120 кадров/с.

<br />

## Тесты в реальных условиях

<div align="center">
<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/bench-apps-dark.svg" />
  <source media="(prefers-color-scheme: light)" srcset="docs/assets/bench-apps-light.svg" />
  <img src="docs/assets/bench-apps-dark.svg" width="900" alt="Сравнение TailRemote с другими программами удалённого доступа — 9 приложений, RTT 240 мс" />
</picture>

<sub>**[▶ Видео 4K60](https://www.youtube.com/watch?v=Bq3B-bukrRM)** · **[Полный отчёт](https://tailremote.com/blog/fastest-remote-desktop-benchmark)** · **[Тесты на Mac](https://tailremote.com/blog/best-remote-desktop-for-mac-benchmark)** · **[Репозиторий тестов](https://github.com/LewisOrton/remote-desktop-benchmark)**</sub>
</div>

<br />

## Быстрый старт

Попросите ИИ-агента установить TailRemote.

```text
Прочитай https://tailremote.com/SKILL.md и установи TailRemote на этот компьютер.
```

Для ручной установки скачайте пакет для своей системы.

| Платформа | Требования | Прямая ссылка |
| :--- | :--- | :--- |
| **macOS** | macOS 13.0+ (Apple Silicon) | [TailRemote-arm64.dmg](https://github.com/LewisOrton/tailremote/releases/latest/download/TailRemote-arm64.dmg) (0.54 МБ) · [Зеркало R2](https://dl.tailremote.com/releases/latest/TailRemote-arm64.dmg) |
| **Windows** | Windows 10 / 11 (x64) | [TailRemote-windows-x64-setup.exe](https://github.com/LewisOrton/tailremote/releases/latest/download/TailRemote-windows-x64-setup.exe) (0.52 МБ) · [Переносная версия .zip](https://github.com/LewisOrton/tailremote/releases/latest/download/TailRemote-windows-x64.zip) · [Зеркало R2](https://dl.tailremote.com/releases/latest/TailRemote-windows-x64-setup.exe) |
| **Linux** | Wayland · Arch (x86_64) · Ubuntu / Debian (amd64 / arm64) | [Arch `.pkg.tar.zst` и Ubuntu/Debian `.deb`](https://github.com/LewisOrton/tailremote/releases/latest) · [Совместимость](linux/README.md) |

1. **Установите хост** на компьютер, которым хотите управлять.
   - В macOS перетащите **TailRemote.app** в `/Applications` и разрешите запись экрана (**Screen Recording**) и использование функций универсального доступа (**Accessibility**).
   - В Windows запустите установщик из одного файла. Подробности см. в [windows/README.md](windows/README.md).
   - В Linux (Wayland) установите пакет `.pkg.tar.zst` или `.deb` и включите службу `tailremote-host.service`. Подробную таблицу совместимости см. в [linux/README.md](linux/README.md).
2. **Включите HTTPS Certificates** в [консоли администратора Tailscale](https://login.tailscale.com/admin/dns). Для локальных сетей, Headscale, NetBird, ZeroTier или собственной конфигурации WireGuard переключите TailRemote в режим **LAN / VPN**.
3. **Подключитесь** через любой браузер по адресу `https://<your-machine>.ts.net:7443` или отсканируйте QR-код в TailRemote. Отдельное приложение для просмотра не требуется. В режиме Tailscale устройству нужен доступ к сети tailnet. В режиме LAN / VPN подключайтесь напрямую.

> **Если в Tailscale или брандмауэре действуют ограничения**, разрешите соединения от устройства просмотра к хосту по `tcp:7443` для веб-интерфейса и по динамическим портам UDP (`udp:*`) для прямой передачи медиаданных WebRTC. Иначе ICE может зависнуть на этапе `checking`.

<br />

## Сравнение с другими решениями

<div align="center">
<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/compare-dark.svg" />
  <source media="(prefers-color-scheme: light)" srcset="docs/assets/compare-light.svg" />
  <img src="docs/assets/compare-dark.svg" width="800" alt="Сравнение TailRemote с TeamViewer, RustDesk, Parsec и Moonlight + Sunshine. Хост 0,5 МБ, любой браузер без приложения, без аккаунта и оплаты, HEVC до 120 кадров/с, виртуальный дисплей и подстройка разрешения, удалённая разблокировка, CLI и SKILL.md для агентов, Linux с Wayland и HDR10 в Windows." />
</picture>
</div>

<details>
<summary>Полная таблица сравнения</summary>

| | **TailRemote** | TeamViewer | RustDesk | Parsec | Moonlight + Sunshine |
| :--- | :---: | :---: | :---: | :---: | :---: |
| **Просмотр в браузере без приложения** | **Любой браузер** | Платно / аккаунт | Pro / предварительная версия | Chromium (хосты Windows) | Нет |
| **Размер хоста** | **~0,5 МБ** (macOS / Windows / Linux) | 65–200 МБ | 26–89 МБ | 50–120 МБ после установки (загрузчик 3–5 МБ) | 10–43 МБ (Sunshine) |
| **Без аккаунта и платных ограничений** | **Да** (AGPL-3.0, P2P) | Платно / всплывающие окна | **Да** (свой сервер) | Аккаунт / платный Warp | **Да** |
| **Аппаратное кодирование HEVC до 120 кадров/с** | **Да** | Нет (до 60 кадров/с) | **Да** | **Да** | **Да** |
| **Виртуальный дисплей и подстройка разрешения** | **Да** (macOS / Windows / Linux) | Платно / ограниченно | Только Windows | Windows (дополнительные функции платные) | Внешний драйвер VDD |
| **Удалённая разблокировка (экран блокировки / UAC)** | **Да** | **Да** | **Да** | **Да** | **Да** |
| **Поддержка ИИ-агентов** | **Да** (CLI и `SKILL.md`) | Нет | Нет | Нет | Нет |
| **Хост для Linux** | **Да** (Wayland · [совместимость](linux/README.md)) | **Да** | **Да** | Только клиент | **Да** |
| **Трансляция HDR10** | **Да** (Windows) | Нет | Нет | Нет | **Да** |
| **Разовая помощь без VPN** | Нет | **Да** | **Да** | Нужен аккаунт | Нет |
| **Цветовая субдискретизация 4:4:4** | Нет (4:2:0) | Нет | **Да** | Платно (Warp) | **Да** |
| **Геймпад** | Нет | Нет | Нет | **Да** | **Да** |

</details>

<br />

## Как устроен TailRemote

<div align="center">
<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/arch-dark.svg" />
  <source media="(prefers-color-scheme: light)" srcset="docs/assets/arch-light.svg" />
  <img src="docs/assets/arch-dark.svg" width="900" alt="Прямое соединение браузера с хостом macOS, Windows или Linux по WebRTC DTLS/SRTP через Tailscale WireGuard или локальную сеть без облачных серверов и ретрансляторов" />
</picture>
<br /><br />
<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/stack-dark.svg" />
  <source media="(prefers-color-scheme: light)" srcset="docs/assets/stack-light.svg" />
  <img src="docs/assets/stack-dark.svg" width="900" alt="Нативные компоненты TailRemote без Electron и Qt. Захват через ScreenCaptureKit, DXGI и Wayland/PipeWire, кодирование HEVC через VideoToolbox, NVENC/AMF/QSV и VA-API, передача через TailRTC." />
</picture>
<br /><br />
<picture>
  <source media="(prefers-color-scheme: dark)" srcset="https://tailremote.com/api/size-history.svg?theme=dark" />
  <source media="(prefers-color-scheme: light)" srcset="https://tailremote.com/api/size-history.svg?theme=light" />
  <img src="https://tailremote.com/api/size-history.svg?theme=dark" width="900" alt="Размер подписанного .dmg для macOS, setup.exe для Windows и пакетов Linux по версиям относительно порога в 500 КБ" />
</picture>
</div>

<br />

- **Собственный движок WebRTC на C**. Компактный стек [`TailRTC`](tailrtc/README.md) на C11 заменяет многомегабайтную библиотеку Google `libwebrtc`. Он поддерживает аппаратное кодирование HEVC/H.264 (`VideoToolbox`, NVENC, AMF, QuickSync, VA-API), звук Opus (Apple `AudioToolbox` в macOS, встроенный `TailOpus` в Windows и Linux), контроль перегрузки сети и каналы данных. Подписанный `.dmg` для macOS занимает **0,54 МБ**.
- **Нативные хосты** напрямую используют API операционной системы. В macOS это AppKit и `Network.framework`, в Windows — Win32/Direct2D и Winsock2 (установщик 0,52 МБ). В Linux ([linux/README.md](linux/README.md)) интерфейс Wayland Hub написан на C11. За звук отвечает PipeWire, за захват экрана и ввод — Wayland и системный портал. Доступен буфер обмена. Поддерживаются автоматическое пробуждение дисплея, запрет перехода в спящий режим и Wake-on-LAN. Хосты обходятся без WebView, FFmpeg и дополнительных DLL среды выполнения.
- **Управление с компьютера и сенсорного экрана**. В macOS и Windows приложение открывается в окне без рамки, в Linux используется нативный интерфейс Wayland Hub. На телефонах и планшетах доступны плавный локальный курсор, плавающие элементы управления с перетаскиванием одним пальцем, клавиши-модификаторы для выбранной ОС (`⌘ ⌃ ⌥ ⇧` / `Ctrl Win Alt`), режимы трансляции **`Maxxing`** и **`Data Saver`**, а также передача файлов перетаскиванием (**Downloads**, **Desktop**, **Clipboard**).
- **Виртуальные дисплеи и удалённая разблокировка**. На Mac без монитора можно создать виртуальный дисплей HiDPI, в Windows — установить подписанный драйвер виртуального дисплея в один клик, а в Linux — использовать виртуальные дисплеи в Hyprland, Sway, GNOME и KDE Plasma 6. Дополнительная локальная фоновая служба позволяет удалённо разблокировать экран и подтверждать запросы UAC.

### Сравнение производительности `TailRTC` и Google `libwebrtc`

Тесты провели на Apple M3 Pro (`macOS 27.2`, `swift test -c release`, коммит `55cca6c`). На рабочем столе с часто меняющимся содержимым проверили режимы `1440p120 HEVC`, `4K60 HEVC` и `1440p60` с ухудшением сети. Потоки Google `libwebrtc` и `TailRTC` передавали на один и тот же приёмник `libwebrtc`, который тестировали как чёрный ящик. UDP-прокси воспроизводил сетевые помехи с фиксированным начальным значением генератора. Подробности приведены в [tailrtc/README.md](tailrtc/README.md).

<div align="center">
<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/bench-tailrtc-dark.svg" />
  <source media="(prefers-color-scheme: light)" srcset="docs/assets/bench-tailrtc-light.svg" />
  <img src="docs/assets/bench-tailrtc-dark.svg" width="900" alt="TailRTC и Google libwebrtc на Apple M3 Pro в сборке Release. Задержка p99 ниже на 87% в 1440p120 HEVC и на 84% в 4K60 HEVC, p95 при перегрузке ниже на 92%. При потерях 3% и RTT 80 мс частота кадров выше в 8,2 раза. Размер файла меньше на 96%." />
</picture>
</div>

<details>
<summary>Подробные результаты сравнения TailRTC и libwebrtc</summary>

| Нагрузка (Apple M3 Pro, Release) | TailRTC | Google libwebrtc M158 | Разница |
| --- | ---: | ---: | ---: |
| 1440p120 HEVC · p99 в стабильном режиме (120,3 кадр/с, 0 против 20 пропусков) | **11,7 мс** | 87,3 мс | **-87%** |
| 1440p120 HEVC · p99 за весь тест (351/351 против 341/361 декодировано) | **33,4 мс** | 159,8 мс | **-79%** |
| 4K60 HEVC · p99 за весь тест (60,0 кадр/с, 0 против 11 пропусков) | **23,9 мс** | 151,2 мс | **-84%** |
| 1440p60 смена скорости 20→4→15 Мбит/с · p95 (139 против 2 930 пропусков) | **126 мс** | 1 723 мс | **-92%** |
| 1440p60 H.264 локальная сеть без помех (0 пропусков) | **60,0 кадр/с** | 0,5 кадр/с | **120×** |
| 1440p60 · потери 3% + 80 мс RTT (0 потерь в очереди) | **39,6 кадр/с** | 4,8 кадр/с | **8,2×** |
| 79,8 КиБ упорядоченная доставка по DataChannel (SCTP) | **24,9 мс** | 27,0 мс | **-8%** |
| Размер файла (сжатый подписанный `.dmg` и несжатый `WebRTC.framework` для arm64) | **0,49 МБ** | 12,1 МиБ | **-96%** |

</details>

### Производительность `TailHTTP` в macOS, Windows и Linux

На всех трёх платформах сторонние HTTP-библиотеки (`FlyingFox 0.27.1` в macOS, `cpp-httplib 0.20.1` в Windows и `GNU libmicrohttpd 1.0.11` в Linux) заменили собственными серверами `TailHTTP`. Они реализуют HTTP/1.1 по RFC 9112 без внешних HTTP-зависимостей. Соответствие контракту проверили методом чёрного ящика.

<div align="center">
<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/bench-tailhttp-dark.svg" />
  <source media="(prefers-color-scheme: light)" srcset="docs/assets/bench-tailhttp-light.svg" />
  <img src="docs/assets/bench-tailhttp-dark.svg" width="900" alt="Тест TailHTTP через петлевой интерфейс. Загрузка в macOS — 1 901 МиБ/с, в Windows — 715 МиБ/с, в Linux — 3 750 МиБ/с. Пиковое потребление памяти снизилось на 97%, 89% и 57% соответственно." />
</picture>
</div>

<details>
<summary>Подробные результаты тестов TailHTTP через петлевой интерфейс (macOS, Windows и Linux)</summary>

| Платформа и библиотека для сравнения | Метрика | TailHTTP | Исходный результат | Разница |
| --- | --- | ---: | ---: | ---: |
| **macOS** (M3 Pro, сравнение с FlyingFox 0.27.1) | 256 МиБ скачивание | **1 901 МиБ/с** | 1 163 МиБ/с | **1,63×** |
| **macOS** | 256 МиБ отправка | **1 025 МиБ/с** | 528 МиБ/с | **1,94×** |
| **macOS** | 64 МиБ отправка частями | **513 МиБ/с** | 121 МиБ/с | **4,25×** |
| **macOS** | 256 МиБ пиковое потребление ОЗУ | **8,3 МиБ** | 267,8 МиБ | **-97%** |
| **macOS** | Размер файла без отладочных символов | **1,47 МиБ** | 2,28 МиБ | **-35%** |
| **Windows** (i9-14900K, сравнение с cpp-httplib 0.20.1) | 256 МиБ скачивание | **715 МиБ/с** | 388 МиБ/с | **1,84×** |
| **Windows** | 256 МиБ отправка | **697 МиБ/с** | 568 МиБ/с | **1,23×** |
| **Windows** | Параллельные запросы к API + 256 МиБ | **10,2 тыс. запр./с** | 1,57 тыс. запр./с | **6,46×** |
| **Windows** | 256 МиБ пиковое потребление ОЗУ | **30,8 МиБ** | 283,4 МиБ | **-89%** |
| **Windows** | 32 клиента с Keep-Alive | **16,8 тыс. запр./с** | 14,7 тыс. запр./с | **+15%** |
| **Linux** (Ryzen 5 4600H, сравнение с libmicrohttpd 1.0.11) | 256 МиБ скачивание | **3 750 МиБ/с** | 3 281 МиБ/с | **+14%** |
| **Linux** | 256 МиБ отправка | **2 929 МиБ/с** | 2 561 МиБ/с | **+14%** |
| **Linux** | 64 МиБ отправка частями | **2 189 МиБ/с** | 1 791 МиБ/с | **+22%** |
| **Linux** | Параллельные запросы к API + 256 МиБ | **216,9 тыс. запр./с** | 181,7 тыс. запр./с | **+19%** |
| **Linux** | 32 клиента с Keep-Alive (p99 0,35 против 0,43 мс) | **325,6 тыс. запр./с** | 277,7 тыс. запр./с | **+17%** |
| **Linux** | 256 МиБ пиковое потребление ОЗУ | **2,62 МиБ** | 6,14 МиБ | **-57%** |
| **Linux** | Размер файла без отладочных символов | **26,4 КиБ** | 260,2 КиБ | **-90%** |

</details>

<br />

## Командная строка и ИИ-агенты

В macOS, Windows и Linux доступна утилита `tailremote` с текстовым выводом для пользователей и ИИ-агентов. Подробнее см. в [SKILL.md](SKILL.md).

```sh
tailremote start                                           # Запустить хост в фоне и вывести URL (в Linux — tailremote up)
tailremote status                                          # Показать URL, дисплеи, разрешения, активные сеансы и узлы
tailremote wake <peer|mac>                                 # Разбудить узел по LAN или через ретранслятор Tailnet (macOS / Windows)
tailremote display add --width 1920 --height 1080 --hidpi  # Создать виртуальный дисплей HiDPI с масштабом 2× (macOS)
tailremote stop                                            # Остановить хост (в Linux — systemctl --user stop tailremote-host.service)
```

<details>
<summary><b>Сборка из исходного кода и разработка</b></summary>

<br />

```sh
# macOS (Swift 5.10+ / Xcode Command Line Tools)
./macos/install.sh
open ~/Applications/TailRemote.app

# Windows (CMake 3.24+ / Visual Studio 2022 Build Tools)
.\windows\build.ps1 -Architecture x64

# Linux (CMake + Ninja + Wayland + PipeWire + OpenSSL)
cmake -S linux -B linux/build -G Ninja -DCMAKE_BUILD_TYPE=Release
cmake --build linux/build
```

В **[docs/DEVELOPMENT.md](docs/DEVELOPMENT.md)** описаны нотариальное заверение приложения у Apple (`macos/release.sh`), инструменты измерения производительности и запуск сквозных тестов.

</details>

<br />

## Принципы разработки

Авторы [исходного проекта TailRemote](https://github.com/LewisOrton/tailremote) публикуют код и самостоятельно определяют направление разработки. Чтобы сохранить независимость реализации, они не принимают внешние патчи, готовые реализации и запросы на слияние (PR закрываются автоматически). Помочь можно через [Issues](https://github.com/LewisOrton/tailremote/issues). Опишите ошибку и шаги для её воспроизведения, приложите тестовый пример или данные диагностики в реальных условиях, включая вывод `tailremote status`. Также можно предложить новые функции и идеи по дизайну.

<br />

## Динамика звёзд на GitHub

<div align="center">
<picture>
  <source media="(prefers-color-scheme: dark)" srcset="https://tailremote.com/api/stars.svg?theme=dark" />
  <source media="(prefers-color-scheme: light)" srcset="https://tailremote.com/api/stars.svg?theme=light" />
  <img src="https://tailremote.com/api/stars.svg?theme=dark" width="900" alt="Изменение числа звёзд TailRemote на GitHub" />
</picture>
</div>

<br />

## Поддержка проекта

Если TailRemote помог вам сэкономить на подписке или упростил удалённый доступ, вы можете поддержать дальнейшую разработку.

[![Buy Me a Coffee](https://img.shields.io/badge/Buy%20Me%20a%20Coffee-Support%20TailRemote-FFDD00?style=for-the-badge&logo=buy-me-a-coffee&logoColor=000000)](https://buymeacoffee.com/lewisorton)

---

<div align="center">

<sub>
Лицензия <a href="LICENSE">AGPL-3.0</a> · <a href="SECURITY.md">Безопасность</a> · <a href="THIRD_PARTY_LICENSES.md">Лицензии сторонних компонентов</a> · Проект не связан с Tailscale Inc.<br />
Автор — <a href="https://lewiso.com/about">Lewis Orton</a> · <a href="https://x.com/mumblinglewis">X (@mumblinglewis)</a> · <a href="https://buymeacoffee.com/lewisorton">Поддержать автора</a>
</sub>

</div>
