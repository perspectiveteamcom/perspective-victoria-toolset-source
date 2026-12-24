# Встановлення центрального сервера

Потрібні Linux AMD64 або ARM64, Docker Compose, місце для томів і резервних копій, DNS-ім’я та TLS-сертифікат для входу телеметрії.

1. Клонуйте репозиторій налаштування в `/opt/victoria`, завантажте архів для архітектури сервера, перевірте `SHA256SUMS` і розпакуйте архів за [інструкцією встановлення](https://github.com/perspectiveteamcom/perspective-victoria-setup#readme).
2. З каталогу `/opt/victoria` запустіть `./observability` і виберіть **1. Центр: початкове налаштування та запуск**. Майстер створить відсутні доступи в `.env` і `secrets/auth.yml`, підготує переглядачі й запустить центральні служби. Для служб центру зарезервовано обліковий запис VictoriaMetrics із ID `1`.
3. У меню **Налаштувати HTTPS endpoint / конфіг Nginx** перевірте готовий проксі або підготуйте конфігурацію Nginx. URL, доступний із серверів магазинів, використовується як `endpoint` у профілях.
4. Відкрийте Grafana через приватний доступ і перевірте посилання на Logs і Traces. Для посилань зі Slack задайте `GRAFANA_ROOT_URL` у `.env` і повторно застосуйте налаштування центру через майстер.

[Довідка майстра](shell-manager.md) · [Приклад параметрів .env](https://github.com/perspectiveteamcom/perspective-victoria-setup/blob/main/.env.sample)

## Вхід HTTPS і панелі

На хості Nginx передає дозволені маршрути даних у `vmauth` на `127.0.0.1:8427`. Доступ до даних визначає токен Bearer. Grafana має окремий приватний вхід на `127.0.0.1:3000`. У прикладі конфігурації використовується домен `telemetry.example.com`. [Конфігурація Nginx](https://github.com/perspectiveteamcom/perspective-victoria-setup/blob/main/central/nginx/nginx-telemetry.conf)

| Призначення | Маршрути входу телеметрії |
| --- | --- |
| Запис OTLP | `/v1/traces`, `/v1/metrics`, `/v1/logs` |
| Запис метрик Prometheus | `/prometheus/api/v1/write` |
| Запити й профілі | `/metrics/api/v1/`, `/logs/select/`, `/traces/select/`, `/profiles/` |

Із сервера магазину перевірте HTTPS-вхід. Замініть домен на свій.

```bash
curl -sS -o /dev/null -w '%{http_code}\n' https://telemetry.example.com/v1/traces   # 401 без токена
curl -sS -o /dev/null -w '%{http_code}\n' https://telemetry.example.com/metrics     # 404
```

Сервери магазинів ініціюють HTTPS до центру. Спільні перевірки центру також використовують вихідний HTTPS до публічних адрес магазинів. Docker публікує адміністративні порти тільки на loopback. [Схема мережі та доступів](../../common/architecture.md#зберігання-й-доступ)

## Підключення магазинів

Через майстер підготуйте й підключіть комплект для кожного середовища. Майстер реєструє спільні перевірки й правила, встановлює панелі Grafana та експортує архів із файлами для VPS. Для stage і production використовуйте окремі slug і облікові записи. [Інструкція з підключення магазину](../project-installation/project-installation.md)

Після підключення першого комплекту [налаштуйте сповіщення Grafana у Slack](grafana-slack.md). Майстер встановлює правила й шаблони повідомлень. Контактну точку та політики створіть у Grafana.

Для правил vmalert окремо налаштуйте [маршрути Alertmanager](../../common/customization.md#маршрути-сповіщень). За замовчуванням вони ведуть у локальний `alert-sink`. Налаштуйте [резервне копіювання центру](../maintenance.md#центральний-сервер).
