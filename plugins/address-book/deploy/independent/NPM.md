# TailRemote 7.7 с Nginx Proxy Manager

Этот вариант предназначен для VPS, где Nginx Proxy Manager (NPM) уже занимает 80 и 443. Он завершает HTTPS и передаёт WSS и HTTP во внутренний Caddy. Порт 8080 на хосте не публикуется. Служба книги остаётся в закрытой сети. TURN работает напрямую. Для отдельного VPS без NPM используйте обычный README.md.

## Обновление из Docker Hub для пилота Linux amd64

Для перехода с TailRemote 7.7 npm77-58ee4da42162 скопируйте только [compose.registry.yaml](compose.registry.yaml) рядом с compose.pilot.yaml. Закройте удалённые сеансы, сохраните доступ по SSH. Однократно выполните в этом каталоге

```bash
(
  set -e
  umask 077
  docker compose -f compose.registry.yaml config --quiet
  db="before-book-$(date -u +%Y%m%d%H%M%S).db"
  docker compose -f compose.pilot.yaml exec -T server /server backup "/data/$db"
  docker compose -f compose.pilot.yaml cp "server:/data/$db" "./$db"
  chmod 600 "$db"
  sed -i.before-book 's/^COMPOSE_FILE=.*/COMPOSE_FILE=compose.registry.yaml/' .env
  grep -qx 'COMPOSE_FILE=compose.registry.yaml' .env
  docker compose up -d --pull always
)
```

Переменная COMPOSE_FILE в оболочке должна быть снята. Если строки COMPOSE_FILE в .env нет, добавьте `COMPOSE_FILE=compose.registry.yaml` и выполните команду запуска. Сохраните копии базы и .env.before-book в защищённом месте. Имя проекта tailremote-independent, сеть NPM, каталоги Certbot и тома остаются прежними. Во время замены контейнеров соединения прервутся. После восстановления хосты подключатся со своими ключами. Проверьте `docker compose exec -T server /server diagnostics`, число serverRegistrations и relayStatus. Обновите страницу книги. При ошибке 502 после смены адреса шлюза повторно сохраните Proxy Host в NPM для обновления разрешения имени.

Дальнейшие обновления этого канала выполняются одной командой

```bash
docker compose up -d --pull always
```

Канал [shu1t3/tailremote-pilot](https://hub.docker.com/r/shu1t3/tailremote-pilot/tags) использует подвижную метку server-npm77. Первый выпуск редактора карточек закреплён как server-npm77-bf27329f22c4. Для возврата к локальной версии 7.7 на той же схеме 5 восстановите строку COMPOSE_FILE=compose.pilot.yaml и выполните `docker compose up -d --pull never`. Сохраните локальные образы. Старая версия скрывает карточки по ID. Не удаляйте тома и не восстанавливайте снимок поверх работающего сервера.

## Постоянный адрес NPM для установленного пилота

После перехода на compose.registry.yaml закройте сеансы и скопируйте [npm-network.sh](npm-network.sh) в каталог .env на VPS. Подсеть 10.77.73.0/29 должна быть свободна, в том числе в маршрутах VPN. Скрипт создаёт внутреннюю сеть tailremote-npm с пулом 10.77.73.0/30, подключает к ней существующий goodcom-npm с адресом 10.77.73.6 за пределами пула, сохраняет .env.before-npm-…, обновляет NPM_NETWORK и NPM_IP и применяет конфигурацию Caddy. Остальные подключения NPM сохраняются. Выполните по SSH из каталога проекта.

```bash
sh npm-network.sh goodcom-npm
docker compose run --rm --no-deps check
```

Сохраните в Proxy Host назначение http://tailremote-gateway:8080. При 502 повторно сохраните Proxy Host. Для возврата скопируйте резервный файл обратно в .env и выполните `docker compose up -d --no-deps caddy`, сверив адрес в прежней сети.

Перезапуск сохраняет сетевое подключение того же контейнера. Для автоматического подключения при **пересоздании** добавьте в Compose самого NPM внешнюю сеть и адрес. Объедините фрагмент с имеющимися разделами, подставьте имя сервиса NPM, сохраните его старые сети и алиасы. Если сервис использовал неявную сеть default, явно оставьте `default: {}` среди его сетей.

```yaml
services:
  nginx-proxy-manager:
    networks:
      # Сохраните здесь все прежние сети сервиса.
      tailremote-npm:
        ipv4_address: 10.77.73.6
networks:
  tailremote-npm:
    external: true
```

Проверьте `docker compose config --quiet` в проекте NPM перед его следующим обновлением. Если контейнер уже заменили без этого изменения, повторите запуск npm-network.sh в каталоге TailRemote.

## Быстрый запуск из готовых образов на Linux amd64

Если NPM уже настроен и .env заполнен по разделам 1–2, загрузите только tailremote-npm-amd64.tar.gz в каталог с .env и выполните один раз

```bash
tar -xzf tailremote-npm-amd64.tar.gz &&
docker load -i tailremote-images.tar &&
docker compose -f compose.pilot.yaml up -d --wait --wait-timeout 300
```

Архив содержит готовые образы и один файл Compose. Сохраняются .env, имя проекта и тома. Сборка и доступ к реестру на VPS не требуются. Ключ -f выбирает новый файл, даже если COMPOSE_FILE в .env ссылается на прежнюю пару файлов. Для следующих запусков достаточно последней команды. Для проверки выполните `docker compose -f compose.pilot.yaml ps -a` и `docker compose -f compose.pilot.yaml run --rm --no-deps check`. Для этого варианта пропустите команды сборки ниже.

## 1. DNS и сертификаты

1. Создайте две A-записи book и turn на публичный IPv4 VPS. В Cloudflare переключите только эти записи на DNS only. Не оставляйте AAAA для непроверенного маршрута. Проверьте с другого устройства, что оба имени возвращают IPv4 VPS. Порты 80 и 443 остаются у NPM. Разрешите также 3478 TCP и UDP, 5349 TCP и 49160–49259 UDP.
2. В NPM в разделе сертификатов запросите **отдельный** сертификат Let's Encrypt только для домена TURN. Не используйте wildcard, общий сертификат нескольких сайтов или Origin CA. Проксировать порт 5349 через Proxy Host не нужно. Если получаете сертификат через HTTP, входящий 80 должен вести в NPM.
3. Определите имя каталога этого сертификата, имя сети и текущий IPv4 контейнера NPM. Замените goodcom-npm именем своего контейнера. Выполняйте под пользователем, которому доступны файлы Docker. Команды не выводят закрытые ключи.

```bash
docker inspect goodcom-npm --format '{{range $name,$net := .NetworkSettings.Networks}}{{println $name $net.IPAddress}}{{end}}'
LE=$(docker inspect goodcom-npm --format '{{range .Mounts}}{{if eq .Destination "/etc/letsencrypt"}}{{.Source}}{{end}}{{end}}')
printf '%s\n' "$LE"
for f in "${LE:?}/live"/npm-*/fullchain.pem; do
  [ -f "$f" ] || continue
  echo "$f"
  openssl x509 -in "$f" -noout -dates -ext subjectAltName
done
```

Запишите имя вида npm-7 из пути с единственным DNS-именем TURN. Для него должны существовать обе папки live/npm-7 и archive/npm-7. При другом формате хранилища этот вариант неприменим. Не монтируйте весь том сертификатов. Экспортёр раз в 10 секунд читает пару по ссылкам Certbot, проверяет имя, срок и соответствие ключа. При продлении в том же каталоге coturn получает обновление автоматически. При перевыпуске под другим номером измените NPM_TURN_CERT и повторите запуск.

## 2. Установка

Используйте актуальный Docker Compose с поддержкой !override (2.24.4 или новее). Запускайте команды в Bash. Для замены **не запустившегося** проекта из предыдущего комплекта загрузите архив и его .sha256 в новый каталог рядом с прежним. Пример для каталога ~/tailremote/npm77. Существующую рабочую установку предварительно сохраните по инструкции README.md. Не удаляйте тома. Сохраните имя проекта tailremote-independent.

```bash
cd ~/tailremote/npm77 &&
sha256sum -c tailremote-independent.tar.gz.sha256 &&
test ! -e tailremote-independent &&
tar -xzf tailremote-independent.tar.gz &&
cd tailremote-independent &&
chmod 600 .env
openssl rand -hex 32
nano .env
```

Заполните .env. Замените все примеры. Используйте вывод openssl в одинарных кавычках как пароль книги. Он отличается от PIN компьютера. Путь NPM_LE_DIR берётся из переменной LE выше. В NPM_IP нужен точный IPv4 контейнера на выбранной сети, без маски. Оставьте COMPOSE_FILE как указано. Не экспортируйте переопределения этих переменных в оболочке.

```dotenv
COMPOSE_FILE=compose.yaml:compose.npm.yaml
BOOK_DOMAIN=book.example.org
TURN_DOMAIN=turn.example.org
TURN_PUBLIC_IP=203.0.113.10
TAILREMOTE_SERVER_SECRET='ЗАМЕНИТЕ'
TAILREMOTE_DISABLE_BOOK_CACHE=0
TURN_MIN_PORT=49160
TURN_MAX_PORT=49259
NPM_NETWORK=example_default
NPM_IP=172.19.0.3
NPM_LE_DIR=/var/lib/docker/volumes/example_letsencrypt/_data
NPM_TURN_CERT=npm-7
```

## 3. Запуск и проверка

```bash
docker compose config --quiet &&
docker compose up -d --build --wait --wait-timeout 300
docker compose ps -a
docker compose exec -T server /server diagnostics
```

Ожидайте init с кодом 0, четыре healthy и relayStatus ready. При ошибке посмотрите `docker compose logs --tail 30 init caddy export coturn`. Если видите попытку занять 80/443, проверьте COMPOSE_FILE. Не останавливайте NPM. При ошибке bind source проверьте оба каталога сертификата.

В NPM добавьте Proxy Host только для имени книги. Используйте схему http, Forward Hostname tailremote-gateway, Forward Port 8080. Включите Websockets Support. На вкладке SSL выберите или выпустите сертификат Let's Encrypt для книги и включите Force SSL. Оставьте стандартную передачу Host, X-Real-IP и X-Forwarded-Proto от NPM. Не добавляйте отдельную авторизацию NPM перед API. Сохраните.

```bash
docker compose run --rm --no-deps --build check
docker compose exec -T -e PROBE_HOST=10.77.72.12 coturn bash /turn/probe.sh
```

При 403 проверьте NPM_IP и заголовки. При 502 проверьте общую сеть и адрес tailremote-gateway:8080. Для общей сети с динамическими адресами перейдите на постоянный адрес по инструкции выше. Если у VPS нет обратного маршрута к своему публичному IP, проверьте HTTPS и WSS с другой сети. Проверьте соединение между компьютерами в режиме «Только ретранслятор». Ожидание 404 на HTTPS домена TURN из обычной инструкции здесь не применяется. За порт 443 отвечает NPM.

Для остановки используйте docker compose down из нового каталога без -v. Не запускайте прежний Compose одновременно. При возврате на автономный вариант сначала освободите 80 и 443 на отдельном стенде.
