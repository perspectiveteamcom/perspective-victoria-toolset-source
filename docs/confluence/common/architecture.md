# Архітектура та розміщення служб

- Один центральний сервер обслуговує багато магазинів. 
- У центрі — сховища, Grafana, алерти, синтетичні перевірки. 
- На сервері магазину — агенти: читають локальні журнали й метрики, приймають телеметрію від PHP і браузера, передають її в центр по HTTPS. 
- Процеси, шляхи, порти та буфери сервера магазину описано в [окремому довіднику](project-server.md).
- Генератор ( observability бінарник ) розділяє комплект середовища на `projects/<slug>/central/` (залишається в центрі) і `projects/<slug>/agent/` (архів передається на сервер магазину). 
- Magento-пакети команда магазину [встановлює вручну через Composer](magento-installation.md).

## Потоки даних

```mermaid
flowchart LR
    Browser[Браузер покупця]
    Operator[Інженер]
    subgraph Shop[Сервер проєкту]
        PHP[Magento: FPM, cron, consumers]
        Logs[Файли журналів]
        Web[Nginx магазину]
        RUM[RUM gateway]
        Profile[Profile gateway]
        Collector[Collector + дискова черга]
        Exporters[Експортери]
        Agent[vmagent + дискова черга]
        PHP -->|OTLP або Zipkin| Collector
        Logs --> Collector
        PHP -->|CPU профілі Excimer| Profile
        Web --> RUM --> Collector
        Exporters -->|scrape| Agent
    end
    subgraph Central[Центральний сервер]
        TLS[HTTPS proxy]
        Auth[vmauth]
        Insert[vminsert] --> Storage[vmstorage]
        Select[vmselect] --> Storage
        VLogs[VictoriaLogs]
        VTraces[VictoriaTraces]
        Pyroscope[Pyroscope]
        Grafana[Grafana]
        Alerts[vmalert] --> AM[Alertmanager] --> Sink[alert-sink]
        Synthetic[Синтетичний браузер] --> SC[synthetic Collector]
        TLS --> Auth
        Auth --> Insert
        Auth --> Select
        Auth --> VLogs
        Auth --> VTraces
        Auth --> Pyroscope
        Grafana -->|читання| Auth
        Alerts -->|запити метрик| Auth
        SC -->|запис| Auth
    end
    Browser -->|HTTPS /__observability/rum| Web
    Collector -->|HTTPS, токен запису| TLS
    Agent -->|HTTPS remote write, токен запису| TLS
    Profile -->|HTTPS, токен запису| TLS
    Operator -->|VPN або захищений proxy| Grafana
    Synthetic -->|HTTPS перевірки сторінок| Web
```

Центральний `vmagent` окремо збирає метрики самих центральних служб і хоста в зарезервований tenant `1`, відокремлений від даних магазинів.

## Центральний сервер: спільні служби

| Служба | Призначення | Стан |
| --- | --- | --- |
| `vmauth` | Перевіряє токен, підставляє tenant | `secrets/auth.yml`; стану не тримає |
| `vminsert` → `vmstorage` ← `vmselect` | Приймання, зберігання (30 днів) і запити метрик | Volume `metrics` |
| `victorialogs` | Журнали, LogsQL (14 днів) | Volume `logs` |
| `victoriatraces` | Траси OTLP, API для Jaeger UI (7 днів) | Volume `traces` |
| `pyroscope` | CPU-профілі PHP (7 днів) | Volumes `profiles*` |
| `grafana` + `grafana-server` | Nginx-вхід (`127.0.0.1:3000`) і власне Grafana; вбудовують Jaeger UI та VictoriaLogs UI через datasource proxy | Volume `grafana` |
| `vmagent` + `node-exporter` | Метрики центральних служб і хоста в tenant `1`, кожні 15 с | Черга `metrics-queue` |
| `vmalert` | Правила `config/central-alerts.yml`, кожні 30 с | Пише recording rules у tenant `1` |
| `alertmanager` → `alert-sink` | Групування, silence, доставка; типовий receiver — локальний `alert-sink` на `127.0.0.1:9094` | Volume `alerts` |

HTTPS proxy на вході центру встановлюється окремо від Compose (приклад — `central/nginx/nginx-telemetry.conf`): завершує TLS, пропускає тільки маршрути даних, блокує службові шляхи. 
Туди ж - Grafana ( але бажано через VPN/basic ).
Робочий канал сповіщень (email, Slack) адміністратор додає в `alertmanager` окремо; без нього зовнішніх повідомлень немає.

## Центральний сервер: спільні перевірки й правила проєктів

Під час підключення середовища майстер читає конфігурацію з його комплекту й додає цілі та правила до спільних служб. Проєкти зберігають окремі облікові записи VictoriaMetrics.

| Служба | Призначення |
| --- | --- |
| `storefront-probe` і `storefront-vmagent` | HTTP-перевірки магазинів і запис метрик у відповідні облікові записи |
| `synthetic` і `synthetic-collector` | Chromium виконує сценарії в окремому контексті для кожного магазину. Collector передає метрики й журнали до відповідного облікового запису |
| `project-vmalert` | Правила з `central/alerts.yml` виконуються в межах облікового запису свого проєкту. Сповіщення надходять у спільний Alertmanager |
| Grafana | Джерела даних і панелі Overview та Frontend додаються до папки відповідного середовища |

## Мережа та доступи

- Єдиний вхідний порт — `443` HTTPS центру; 
- API перевіряє Bearer-токен на всіх запитах. Сервер проєкту ініціює вихідні HTTPS до центру; 
- для synthetic-перевірок ( шось типу автотестів ) центру потрібен вихідний HTTPS до магазину. 
- Центр не потребує SSH-доступу до магазинів і не опитує їхні приватні DB/Redis/FPM endpoints. 
- Опубліковані на хості лише loopback-порти: Grafana `3000`, vmauth `8427`, Alertmanager `9093`, alert-sink `9094`; 
- сховища і інші сервіси залишаються у внутрішній Docker-мережі.

Кожне середовище має tenant ID і пару токенів запису/читання; tenant підставля `vmauth`. Розділення tenant не замінює права користувачів Grafana: перед зовнішнім доступом налаштуйте окремі організації та дозволені datasources — назви папок дані не ізолюють.

## Межі збору

- Типова вибірка трас — 10% кореневих; `Sampled slow operations` і span metrics описують лише записані спани. 
- Collector видаляє SQL-текст, повні URL і чутливі атрибути; 
- при цьому маскування довільного тексту журналів не гарантує видалення всіх персональних даних. 
- (?)Після втрати хоста сховища не відновлюються без [резервної копії](maintenance.md).

Порядок розгортання: [центральний сервер](central-installation.md) (оновлення — [central-update.md](central-update.md)), [підключення проєкту](project-installation.md), [перевірка даних](project-checks.md), робота у Grafana описана в однойменному розділі.
