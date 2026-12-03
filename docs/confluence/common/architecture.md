# Архітектура Perspective Victoria

Один центральний стек зберігає телеметрію магазинів, надає доступ через Grafana й виконує зовнішні перевірки. Агенти на серверах магазинів збирають локальні дані й передають їх у центр. Кожне середовище, наприклад stage чи production, має власний ідентифікатор проєкту, обліковий запис у сховищі та доступи.

## Телеметрія зі сторони магазину

```mermaid
flowchart TB
    Customer["Браузер покупця"]
    Operator["Інженер"]

    subgraph Shop["Сервер магазину"]
        Web["Публічний вебвхід магазину"]
        PHP["Magento · FPM, cron, consumers"]
        LogFiles["Журнали Magento"]
        Exporters["Локальні джерела метрик та експортери"]
        Rum["RUM gateway"]
        Profile["Profile gateway"]
        Collector["OpenTelemetry Collector"]
        Agent["vmagent"]
        Web -->|RUM| Rum --> Collector
        PHP -->|OTLP або Zipkin| Collector
        LogFiles --> Collector
        Exporters -->|scrape| Agent
        PHP -->|Профілі Excimer| Profile
    end

    subgraph Center["Центральний сервер"]
        TLS["HTTPS-проксі на хості"]
        Auth["vmauth · перевірка токена й маршрутизація"]
        DashboardProxy["Nginx · grafana"]
        Grafana["grafana-server"]
        Insert["vminsert"]
        Storage["vmstorage"]
        Select["vmselect"]
        VL["VictoriaLogs"]
        VT["VictoriaTraces"]
        Pyro["Pyroscope"]
        TLS --> Auth
        DashboardProxy --> Grafana
        Grafana -->|Читання через datasource| Auth
        Auth -->|Запис метрик| Insert --> Storage
        Auth -->|Запити метрик| Select --> Storage
        Auth -->|Журнали| VL
        Auth -->|Траси| VT
        Auth -->|CPU-профілі| Pyro
    end

    Customer -->|HTTPS /__observability/rum| Web
    Collector -->|HTTPS · OTLP| TLS
    Agent -->|HTTPS · remote write| TLS
    Profile -->|HTTPS · профілі| TLS
    Operator -->|Приватний доступ| DashboardProxy
```

Агенти ініціюють HTTPS-з’єднання з центром і використовують токен запису свого середовища. Grafana читає дані через `vmauth` з токеном відповідного джерела. Метрики зберігаються у VictoriaMetrics, де `vminsert`, `vmstorage` і `vmselect` є трьома ролями одного кластера. VictoriaLogs і VictoriaTraces у цьому стеку працюють як окремі одновузлові служби.

Склад агентів залежить від увімкнених функцій і способу встановлення. Налаштування системних служб, локальних портів і черг описано в [довідці сервера проєкту](../devops/project-instance/project-server.md). Magento-пакети встановлює команда магазину [через Composer](../devops/project-installation/magento-installation.md).

## Спільні перевірки, метрики центру й алерти

```mermaid
flowchart TB
    Shop["Публічні HTTPS-адреси магазинів"]

    subgraph Checks["Перевірки, що виконуються в центрі"]
        Probe["storefront-probe · Blackbox Exporter"]
        ProbeAgent["storefront-vmagent"]
        Browser["synthetic · Chromium"]
        BrowserCollector["synthetic-collector · OTLP"]
        ProbeAgent -->|scrape /probe| Probe
        Browser -->|Результати сценаріїв| BrowserCollector
    end

    subgraph Backend["Маршрути запису й запитів"]
        Auth["vmauth"]
        Insert["vminsert"]
        Select["vmselect"]
        Storage["vmstorage"]
        Logs["VictoriaLogs"]
        Auth -->|Метрики| Insert --> Storage
        Auth -->|Журнали| Logs
        Select --> Storage
    end

    subgraph Alerts["Спостереження за центром і обчислення правил"]
        Host["node-exporter і метрики центральних служб"]
        OpsAgent["vmagent"]
        OpsRules["vmalert · правила центру"]
        ProjectRules["project-vmalert · правила проєктів"]
        Grafana["Grafana Alerting"]
        AM["Alertmanager"]
        Sink["alert-sink"]
        Contacts["Контактні точки Grafana"]
        Host -->|scrape| OpsAgent
        OpsRules -->|Сповіщення| AM --> Sink
        ProjectRules -->|Сповіщення| AM
        Grafana --> Contacts
    end

    Probe -->|HTTP-перевірки| Shop
    Browser -->|Браузерні сценарії| Shop
    ProbeAgent -->|Метрики · ID облікового запису| Insert
    BrowserCollector -->|OTLP · токен запису проєкту| Auth
    OpsAgent -->|Метрики · обліковий запис 1| Insert
    OpsRules -->|Запити · обліковий запис 1| Select
    ProjectRules -->|Запити · обліковий запис проєкту| Select
    OpsRules -->|Recording rules| Insert
    ProjectRules -->|Recording rules| Insert
    Grafana -->|Читання через datasource| Auth
```

Один Blackbox Exporter виконує HTTP-перевірки всіх підключених магазинів. Спільний `storefront-vmagent` збирає їх і передає в `vminsert` з ідентифікаторами облікових записів із центрального реєстру. Chromium відкриває окремий контекст для кожного сценарію. Collector зберігає окремі маршрути експорту та черги проєктів, щоб записувати їхні метрики й журнали з відповідними токенами.

`project-vmalert` обчислює власні правила з `central/alerts.yml` у межах облікового запису кожного проєкту. Стандартні правила проєктів обчислює Grafana Alerting. Її контактні точки налаштовують окремо від центрального Alertmanager. За типової конфігурації Alertmanager передає сповіщення в локальний `alert-sink`.

## Що робить майстер

1. Читає профіль середовища з `config/projects/<slug>.yaml` і використовує його облікові дані з `secrets/tenants/`.
2. Генерує комплект у `projects/<bundle>/`. `central/` містить конфігурацію перевірок, правил і Grafana. `agent/` містить файли для сервера магазину.
3. Під час підключення реєструє активний комплект, оновлює спільні перевірки й правила та встановлює джерела даних і панелі **Overview** та **Frontend**. Нове середовище не створює окремих контейнерів для цих перевірок і правил.
4. Експортує `agent/` з доступом на запис для команди магазину. Центральні конфігурації й доступи на читання залишаються в центрі.

Повторна генерація може створити каталог із часовою позначкою. Активний комплект визначає збережений список Compose, а не назва чи дата каталогу. Згенеровані Compose-файли для спільних служб лежать у `.local/storefront/`, `.local/synthetic/` та `.local/project-alerts/`. [Як майстер зберігає конфігурацію](../devops/central-instance/shell-manager.md#що-зберігає-майстер)

## Зберігання й доступ

| Дані | Типовий строк | Том Compose |
| --- | --- | --- |
| Метрики VictoriaMetrics | 30 днів | `metrics` |
| Журнали VictoriaLogs | 14 днів | `logs` |
| Траси VictoriaTraces | 7 днів | `traces` |
| Профілі Pyroscope | 7 днів | `profiles`, `profiles-compactor`, `profiles-metastore` |

Окремі томи зберігають стан Grafana й Alertmanager, чергу центрального `vmagent` та черги синтетичного Collector. Порядок копіювання наведено в [інструкції з експлуатації](../devops/maintenance.md#центральний-сервер).

- Хостовий HTTPS-проксі приймає запити на `443` і передає дозволені маршрути даних у `vmauth`. Вхід до Grafana окремий і зазвичай доступний через VPN, SSH-тунель або захищений проксі.
- Docker публікує на loopback Grafana (`3000`), `vmauth` (`8427`), Alertmanager (`9093`) та `alert-sink` (`9094`). Сховища й спільні проєктні служби працюють у внутрішній мережі Compose.
- Центр звертається до публічних HTTPS-адрес магазинів для HTTP- і браузерних перевірок. Приватні MySQL, Redis і PHP-FPM опитують агенти на сервері магазину.
- Tenant у сховищі визначає, до чиїх даних має доступ токен. У Grafana доступ визначають права користувачів і джерел даних. Папка та фільтри панелі самі по собі не обмежують доступ.
- Типова вибірка кореневих трас становить 10%. Collector відфільтровує налаштовані чутливі атрибути. Вміст довільних рядків журналу залежить від самого застосунку.

[Центральне встановлення](../devops/central-instance/central-installation.md) · [Підключення магазину](../devops/project-installation/project-installation.md) · [Перевірка даних](../devops/project-checks.md) · [Робота з Grafana](grafana.md)
