# Сервер проєкту: що там функціонує

Довідник по серверу магазину: процеси, шляхи, порти та буфери агентів. Архітектуру й потоки даних описано в [Архітектурі та розміщенні служб](../../common/architecture.md). Нижче `shop-stage` — приклад slug; FPM, Magento cron і consumers — наявні процеси магазину, а не служби платформи: вони отримують змінні оточення з `<agent_root>/php.env` та обгортку `run-with-telemetry`.

## Процеси (native/systemd)

Усі агенти працюють від користувача `observability` (системний, без shell). Юніти: `observability-<slug>-<ім'я>.service` в `/etc/systemd/system/`.

| Юніт (`observability-<slug>-…`) | Процес | Призначення |
| --- | --- | --- |
| `collector.service` | `otelcol-contrib` | Приймає траси/метрики/журнали, читає файли журналів, передає в центр |
| `vmagent.service` | `vmagent-prod` | Scrape експортерів, remote write у центр |
| `rum.service` | `gateways/rum-gateway` | Приймач браузерних вимірювань (функція `rum`) |
| `profiles.service` | `gateways/profile-gateway` | Шлюз CPU-профілів у Pyroscope (функція `profiles`) |
| `node.service` | `node_exporter` | Метрики Linux-хоста |
| `redis.service` | `redis_exporter` | Метрики Redis/Valkey |
| `mysql.service` | `mysqld_exporter` | Метрики MySQL/MariaDB |
| `fpm.service` | `php-fpm_exporter` | Метрики PHP-FPM пулів |
| `opensearch.service` | `elasticsearch_exporter` | Метрики Elasticsearch/OpenSearch |
| `blackbox.service` | `blackbox_exporter` | TCP-перевірка Varnish |

Експортери запускаються лише для обраних у майстрі джерел. Окремого юніта для RabbitMQ немає (vmagent читає Prometheus endpoint брокера), як і окремого Nginx exporter ( його receiver вбудовано в Collector).

## Шляхи

| Шлях | Вміст |
| --- | --- |
| `/usr/local/bin/` | `otelcol-contrib`, `vmagent-prod`, експортери |
| `/opt/observability/<slug>/` (`agent_root`, `0755 root:observability`) | `collector.yaml`, `scrape.yml`, `agent.env`, `php.env`, `write-token` (`0640`), `deployment.json`, `run-with-telemetry`, `exporters/` |
| `/var/lib/observability-<slug>/` (`state_root`) | Дискові черги: Collector `collector/`, vmagent `metrics/`, SQLite профілів `profiles/` |
| `/var/lib/observability-setup/<slug>/` | `settings.json` майстра, `backups/`, receipts |
| Конфігурації магазину, змінені майстром | `zz-observability-<slug>.conf` у каталозі пулів FPM; конфіг-додаток `observability-<slug>.conf` біля unit-файлів служб черг; маркеровані блоки `# observability …` у Nginx; обгортка `run-with-telemetry` у crontab |

Docker: ті самі конфігурації в каталозі агентів, змонтовані в контейнери. Kubernetes: ConfigMap `observability-config`, черги на PVC, Secret `observability-write` із токеном запису.

## Джерела даних агентів

| Джерело | Дані | Доступ |
| --- | --- | --- |
| Файлові журнали Magento | `system.log`, `exception.log`, `cron.log` (типовий набір) | Читання від користувача `observability`; reader стартує з кінця файлу і зберігає позиції |
| Траси/метрики/журнали PHP | OTLP HTTP (нативний Otel) або Zipkin (Compat) | Локальний Collector, без токенів |
| Експортери (таблиця юнітів вище) | Метрики служб і хоста | Loopback; vmagent додає `project`, `environment`, `agent_node` |
| RUM | Web Vitals, перегляди, браузерні помилки | POST `/__observability/rum` через Nginx магазину; браузерний токен не потрібен |

База, Redis/Valkey, RabbitMQ, OpenSearch і Varnish належать магазину; платформа не встановлює їх повторно. Транспортного брокера для телеметрії немає — буфери зберігаються в агентах.

## Порти (native, loopback)

| Служба | Адреса |
| --- | --- |
| Collector OTLP HTTP | `127.0.0.1:4318` (Compat також Zipkin `9411`) |
| Collector метрики / health | `127.0.0.1:8888` / `13133` |
| vmagent | `127.0.0.1:8429` |
| RUM gateway | `127.0.0.1:8081` |
| Profile gateway | `127.0.0.1:8082` |
| Експортери | node `9100`, Redis `9121`, MySQL `9104`, FPM `9253`, OpenSearch `9114`, blackbox `9115` |
| RabbitMQ Prometheus endpoint | Приватний `15692` (задається адресою брокера) |

Порти змінюються в майстрі. Для кількох середовищ на одному хості розділіть порти й `state_root`. Docker/Kubernetes використовують приватні мережі та Service замість loopback.

## Буфери і затримка

| Компонент | Буфер |
| --- | --- |
| Collector | Постійна черга надсилання (`file_storage`), типовий ліміт 5000 запитів; retry без загального ліміту часу |
| vmagent | Дисковий буфер remote write, типовий ліміт 1 GB на адресу |
| Profile gateway | SQLite-черга ~64 MiB; повторна доставка, записи старші 6 днів видаляються |
| RUM gateway | Без постійної черги: звіт у браузері може втратитися до приймання Collector |

Batch timeout Collector — 2 секунди; scrape і flush span metrics ~15 секунд; панелі оновлюються кожні 30 секунд. Кінцева затримка додатково залежить від тривалості PHP-операції, черги, мережі й інтервалу запиту Grafana.

Типова вибірка трас — 10% кореневих, з урахуванням батьківської; відповідь із Varnish/FPC без виклику PHP траси не створює. При заповненні диска чи вичерпанні черг частина нових даних може втратитися: локальний буфер — не резервна копія.

## Токени

Кожне середовище має tenant ID, токен запису й токен читання. Агенти отримують лише write-токен (файл `<agent_root>/write-token`); read-токен лишається в центрі. Tenant підставляє `vmauth` з конфігурації токена — клієнт не обирає обліковий запис довільними заголовками. PHP отримує адреси локальних приймачів без токенів сховища.
