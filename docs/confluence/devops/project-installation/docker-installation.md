# Docker-інфраструктура: підключення обсервабіліті

Контейнеризований магазин: PHP-FPM (і, за потреби, cron, обробники черг, Nginx, БД, Redis) працюють у Docker Compose. Агенти платформи — окремий Compose-проєкт, який приєднується до мережі застосунку. Підтримується будь-який розподіл сервісів: усі в контейнерах або частина на хості — агенти взаємодіють з усім через мережу і не вимагають змін у контейнери на етапі запуску.

Хто за що відповідає:

| Рівень | Хто налаштовує | Де |
| --- | --- | --- |
| Агенти (Collector, vmagent, шлюзи, експортери) | Compose-файл комплекту, правки не потрібні | `<agent_root>/compose.yaml` |
| Оточення PHP-контейнерів | Ви (основа — `docker.fragment.yml`) | Compose застосунку |
| PHP-розширення | Ви, в образі застосунку | Dockerfile застосунку |
| Nginx: маршрут RUM, статус | Ви, у vhost застосунку | Конфіг Nginx (контейнер або хост) |

Передумови: у YAML центру задані `runtime: docker`, `network` (назва Docker-мережі, до якої підключений PHP-контейнер) і `agent_root`; комплект переданий і розпакований.

## 1. Запуск агентів

```bash
cd /opt/observability/shop-stage
docker compose config --quiet
docker compose up -d
docker compose ps
docker compose logs --since 5m collector vmagent
```

`collector` і `vmagent` мають бути `running`. Агенти доступні в мережі застосунку за іменами: Collector — `http://observability-collector:4318` (network alias), RUM-шлюз — `rum-gateway:8080`, шлюз профілів — `profile-gateway:8080`. Порти агентів на хост не публікуються. Черги — у volumes (`collector-queue`, `metrics-queue`, `profile-queue`), переживають перезапуск.

Порти зсередини мережі: Collector OTLP `4318`, метрики `8888`, health `13133`; vmagent `8429`.

## 2. PHP-розширення в образі

Розширення встановлюються в образ застосунку при збірці (не в запущений контейнер). Для Debian-образу на базі офіційного `php:*` у комплекті є `Dockerfile.php` із закріпленими версіями з `php-versions.json`:

- `opentelemetry` та `protobuf` (трасування): `pecl install opentelemetry-<версія> protobuf-<версія> && docker-php-ext-enable opentelemetry protobuf`;
- `excimer` (профілі CPU): збірка з тегу `excimer_commit` з `php-versions.json`.

Передайте свій базовий образ через `PHP_BASE_IMAGE`, зберіть образ і використовуйте його для FPM та служб із трасуванням. Для образів не на базі `php:*` використовуйте пакетний менеджер свого базового образу. Версії розширень мають відповідати `php-versions.json` комплекту — вони сумісні з версією Magento-модуля.

Перевірка в запущеному контейнері:

```bash
docker compose exec php-fpm php --ri opentelemetry
```

## 3. Оточення PHP-контейнерів

Комплект містить `docker.fragment.yml` — готові записи для служб застосунку:

```yaml
services:
  php-fpm:
    env_file:
      - /opt/observability/shop-stage/php.env
    volumes:
      - /opt/observability/shop-stage/php-fpm.conf:${PHP_FPM_CONFIG_DIR}/zz-observability.conf:ro
```

Два механізми обидва обов'язкові: `env_file` дає змінні головному процесу, а відмонтування `php-fpm.conf` (рядки `env[...]` пулу) — робочим процесам, бо FPM очищає їхнє оточення. У `.env` застосунку задайте каталог пулів усередині контейнера:

```dotenv
PHP_FPM_CONFIG_DIR=/usr/local/etc/php-fpm.d      # для офіційного образу php:*-fpm
```

Якщо служба PHP називається не `php-fpm` — перейменуйте ключ у fragment. Якщо пул називається не `www` — замініть заголовок `[www]` у `php-fpm.conf` комплекту. Для окремих служб cron і обробників черг додайте їм той самий `env_file`; монтування конфігурації пулу їм не потрібне.

Об'єднайте записи fragment з Compose застосунку і перестворіть PHP-служби:

```bash
docker compose up -d --force-recreate --no-deps php-fpm cron queue
docker compose exec php-fpm php -r \
  'echo getenv("OTEL_SERVICE_NAME"), PHP_EOL, getenv("OTEL_EXPORTER_OTLP_ENDPOINT"), PHP_EOL;'
```

Очікується `shop-stage-magento` і `http://observability-collector:4318`. Подальші зміни значень робіть у `php.env` і перестворюйте службу — окремий файл читається лише при старті контейнера.

## 4. Nginx: маршрут RUM

Браузер надсилає Web Vitals на `/__observability/rum`; маршрут проксіює в шлюз агентів і не проходить через PHP.

1. У `server`-блок vhost магазину додайте `include` з `nginx-rum.conf` комплекту. Усередині вже прописано `proxy_pass http://rum-gateway:8080/v1/browser` з Docker-DNS резолвером — адресу міняти не потрібно, поки Nginx у тій самій мережі.
2. У `http`-контекст додайте `limit_req_zone` з `nginx-http.conf` комплекту.
3. Якщо Nginx у контейнері — файл комплекту можна змонтувати read-only або скопіювати `location`-блок у конфіг застосунку.
4. Перевірте й перезавантажте: `nginx -t`, потім `docker compose restart nginx` (або `nginx -s reload` на хості).

Валідний POST на `/__observability/rum` отримує HTTP 202.

## 5. Метрики служб (infrastructure)

Для кожного обраного джерела заповніть доступи в `.env` каталогу агентів — адреси є імена служб у мережі або хостові адреси, залежно від того, де працює сервіс:

```dotenv
MYSQL_ADDRESS=db:3306             # контейнер БД у мережі, або 127.0.0.1:3306 для хостової
REDIS_ADDR=redis://redis:6379
PHP_FPM_SCRAPE_URI=tcp://php-fpm:9000/fpm-status
OPENSEARCH_URI=http://opensearch:9200
```

```bash
docker compose --profile infrastructure --profile mysql up -d
```

Для MySQL створіть користувача моніторингу за окремою інструкцією. Пул FPM має мати `pm.status_path = /fpm-status`. Якщо якийсь сервіс (БД, Redis, Varnish) працює на хості, а не в контейнері — вкажіть його адресу так, як її бачить контейнер vmagent (зазвичай `host.docker.internal` або IP хоста в мережі Docker).

## 6. Перевірка

Відкрийте сторінку магазину, яку обробляє PHP, і пройдіть [перевірки підключення](../project-checks.md). Composer-пакети Magento встановлюйте за [інструкцією Magento-пакетів](magento-installation.md); PHP/Composer-команди виконуйте всередині контейнера застосунку.
