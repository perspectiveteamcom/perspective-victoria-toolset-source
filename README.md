# Моніторинг Magento 2

Цей репозиторій містить вихідний код CLI й агентів, документацію, перевірки та шаблони за замовчуванням. Робочі Compose-файли й базові конфігурації центрального сервера ведуться окремо в репозиторії `perspective-victoria-setup`.

Для збірки архівів для наявного setup checkout виконайте:

```bash
go run ./cmd/package-release --runtime-only --output dist-runtime
```

Команда створює архіви для Linux amd64 та arm64 і файл `SHA256SUMS`. Архів містить CLI, виконувані файли агентів, контексти збірки контейнерів і потрібні ресурси. Для автономної інсталяції з типовими конфігураціями виконайте `go run ./cmd/package-release --output dist`.

Для встановлення з релізу завантажте архів `observability-linux-amd64.tar.gz` або `observability-linux-arm64.tar.gz` для архітектури центрального сервера та файл `SHA256SUMS` з того самого релізу. Приклад для Linux amd64:

```bash
sha256sum --ignore-missing -c SHA256SUMS &&
mkdir -p victoria &&
tar -xzf observability-linux-amd64.tar.gz -C victoria &&
cd victoria &&
./observability
```

Довідка: `./observability --help`. Реліз містить конфігурації, шаблони й виконувані файли для комплектів Linux amd64 та arm64. Для іншої архітектури магазину вкажіть `render-project --architecture arm64` або `--architecture amd64`. Центр та магазини працюють без Go.

На сервері магазину запустіть `sudo ./agent/observability-agent setup`.

Центральний майстер веде через налаштування центру, вибір середовища, підготовку агентів і підключення Grafana. [Опис меню](docs/confluence/devops/shell-manager.md). Для дій на сервері магазину відкрийте [проєктну інструкцію](docs/confluence/devops/project-installation.md).

На сервер магазину потрібні `agent/` з конфігурацією агентів та Magento-пакети, встановлені Composer із GitHub. Центральний сервер зі сховищами й Grafana встановлюють один раз для всіх проєктів.

| Коли читати | Документ |
| --- | --- |
| Керуєте центром і комплектами через інтерактивне меню | [Інтерактивний майстер](docs/confluence/devops/shell-manager.md) |
| Підключаєте магазин | [Встановлення на проєкті](docs/confluence/devops/project-installation.md), [проєктний майстер](docs/confluence/devops/project-shell-manager.md) |
| Готуєте доступ exporter до MySQL | [Користувач БД і перевірка прав](docs/confluence/devops/mysql-monitoring.md) |
| Очищаєте сервер проєкту для повторного тесту | [Звіт і ручна деінсталяція](docs/confluence/devops/project-uninstallation.md) |
| Готуєте комплект у центрі вручну, без майстра | [Ручна підготовка проєкту](docs/confluence/devops/project-central-manual.md) |
| Підключаєте php.env до FPM, cron і consumers | [Оточення PHP за способом запуску](project/agent/php-environment.md) |
| Встановлюєте або розширюєте Magento-модуль | [README модуля](https://github.com/perspectiveteamcom/magento2-observability/blob/main/README.md) |
| Перевіряєте підключення перед робочим запуском | [Перевірки проєкту](docs/confluence/devops/project-checks.md) |
| Шукаєте причину повільної роботи чи помилки | [Grafana](docs/confluence/common/grafana.md), [Jaeger UI та графи трас](docs/confluence/backend/jaeger-ui.md), [профілювання PHP](docs/confluence/devops/project-profiling.md) |
| Обслуговуєте систему | [Експлуатація](docs/confluence/devops/maintenance.md) |
| Додаєте метрики, алерти чи панелі | [Розширення конфігурації](docs/confluence/devops/customization.md) |
| Готуєте спільний сервер | [Встановлення центру](docs/confluence/devops/central-installation.md), [схема системи](docs/confluence/devops/architecture.md) |

Базовий модуль використовує синтаксис PHP 7.4. Поточний комплект фіксує ревізію Otel, яка дозволяє використовувати спільний `composer.lock` для всіх середовищ. Розширення OpenTelemetry потрібне процесам PHP, які записують траси. [Установлення Magento-пакетів](docs/confluence/devops/magento-installation.md)

У `project/` лежать агенти, конфігурації PHP/Nginx і CI-інструмент для магазинів. Magento-модулі мають окремі Composer-репозиторії; їхній код і Git submodules тут відсутні. У вихідному репозиторії в `cmd/observability/` розміщено центральну CLI, в `internal/` — реалізацію команд, у `central/services/` — приймач алертів, у `config/` спільні шаблони обох рівнів, у `tests/` містяться браузерні й PHP-перевірки. Майстер зберігає локальні профілі в `config/projects/<slug>.yaml`. Git ігнорує весь каталог. Для ручного налаштування скопіюйте туди `examples/project.yaml`. Згенеровані `projects/` містять секрети, їх не додають у Git.

`compose.central.yaml` запускає спільний сервер; `compose.yaml` підключає цей самий файл. `config/service-templates.yaml` містить визначення служб для генератора. У Git зберігаються шаблони панелей і provisioning у `config/grafana/`. Генератор читає ці шаблони та створює готові панелі в `projects/<назва>/central/`. Центральний майстер встановлює їх у `config/grafana-central/dashboards/<назва>/`. Grafana показує кожне середовище як папку з панелями **Overview** та **Frontend**. Каталог `config/grafana-central/` генерується локально й виключений із Git.

Git містить спільний код і шаблони. На машині з уже встановленими службами поруч можуть бути приватні `.env`, `secrets/`, `projects/`, `backups/` та `.local/`; вони виключені з Git. Каталог `artifacts/` для роботи платформи не потрібен. Тимчасові результати тестів можна видаляти, резервні копії та робочі конфігурації зберігайте.

Якщо `.env` задає `COMPOSE_FILE`, звичайна команда `docker compose` використовує вказану локальну інсталяцію. Її інструкція може бути в `.local/instance/README.md`. Для нового центрального сервера явно використовуйте `-f compose.central.yaml`.

Для переходу серверних агентів та шлюзів на Go згенеруйте повний native-комплект і запустіть `observability-agent setup --prepare` на сервері магазину.

Оновлення майстра на наявному native-комплекті. Якщо він містить попередню версію шлюзів, updater також підготує Go-бінарники, а наступний запуск `setup --prepare` оновить команди systemd.

```bash
./observability package-setup-update --output exports/setup-update --architecture amd64
# Після перевірки checksum і розпакування на сервері магазину
sudo ./setup-update/observability-agent install-setup-update /path/to/agent
```
