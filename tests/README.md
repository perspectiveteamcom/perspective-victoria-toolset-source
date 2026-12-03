# Перевірки

Для супроводу вихідного коду з кореня репозиторію виконайте тести трьох Go-модулів. Для перевірки конкурентного доступу додайте `-race` до кожної команди. Для інтеграційних тестів генерації та перевірки комплектів установіть архів у тестову копію setup-репозиторію й задайте `VICTORIA_TEST_INSTALLATION` як абсолютний шлях до неї. Ті самі команди без цієї змінної запускають модульні тести.

```console
go test ./...
(cd project/agent/host && go test ./...)
(cd project/agent/profile-gateway && go test ./...)
```

У командах нижче `observability` і `check-php` запускаються з каталогу тестової інсталяції, у яку розпаковано архів релізу.

| Що перевірити | Команда |
| --- | --- |
| Контракти зовнішніх Composer-пакетів на обраних версіях PHP у Docker | `./check-php --modules-dir /path/to/modules --versions 8.2,8.3` |
| Доставка тестових logs, traces і metrics через Collector | `./observability smoke --collector http://127.0.0.1:4318 --backend https://telemetry.example.com` |
| Доставка даних проєкту | `./observability check-project --help` |
| Запис контрольних трас на тестовому storefront | `./observability check-storefront-traces --config storefront.json --output report.json` |
| Стан служб на сервері магазину | `sudo ./agent/observability-agent setup --check` |
| Локальний звіт інвентаризації | `sudo ./agent/observability-agent setup --inventory` |

Для `smoke` передайте тестові токени у змінних `OBSERVABILITY_READ_TOKEN` та `OBSERVABILITY_INGEST_TOKEN`. Команда записує синтетичну телеметрію. Для перевірки storefront використовуйте погоджений тестовий магазин.

Браузерні перевірки у `tests/browser/` використовують Playwright і Chromium з `tools/browser/`. Наприклад, `RUM_SCRIPT=/path/to/rum.js node tests/browser/common-rum.mjs` перевіряє згоду, sampling і Web Vitals на локальній сторінці. Для перевірки навігації в Grafana використовуйте `node tests/browser/overview-navigation.mjs MANIFEST OUTPUT_DIR` зі змінними `GRAFANA_URL` та `GRAFANA_AUTH_FILE`.

## Збірка релізу для розповсюдження

На машині збірки з Git та Go 1.22+ виконайте `go run ./cmd/package-release --output dist` у вихідному репозиторії. Виберіть новий вихідний каталог. Передайте архів для архітектури центру та `SHA256SUMS` оператору. Кожен архів містить Go-бінарники агентів для обох архітектур.
