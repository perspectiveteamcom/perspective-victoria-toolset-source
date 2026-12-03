# Центральний сервер

Linux, Docker Compose, DNS-запис і TLS-сертифікат для домену входу (у прикладах `telemetry.example.com`), диск під дані та резервні копії.

Для установки використовуйте checkout `perspective-victoria-setup` у `/opt/victoria` і розпакуйте в нього runtime-архів для архітектури сервера за інструкцією setup-репозиторію. Самодостатній архів із типовими конфігураціями також підходить для нової установки.

## Установка

```bash
cd /opt/victoria
./observability init          # створює доступи у .env і secrets/auth.yml (0600)
./observability render-central
./observability setup-jaeger   # Jaeger UI + навігація Logs/Traces у Grafana
docker compose -f compose.central.yaml config --quiet
docker compose -f compose.central.yaml up -d
```

`observability init` зберігає наявні доступи при повторному запуску. [.env.sample](https://github.com/perspectiveteamcom/perspective-victoria-setup/blob/main/.env.sample) описує налаштування центру. Додавайте потрібні змінні у згенерований `/opt/victoria/.env`, зберігаючи чинні значення. Для посилань у Slack задайте `GRAFANA_ROOT_URL` як HTTPS-адресу Grafana, яку можуть відкрити одержувачі.
Обліковий запис ID 1 зарезервований під центральні служби.

Альтернатива - інтерактивний майстер `./observability`: «Центр: початкове налаштування та запуск» виконує той самий ланцюжок. Деталі меню - [керування центром](shell-manager.md).

Оновлення файлів релізу впливає тільки на **нові** комплекти ( архіви під оточення ); встановлені агенти та створені архіви не змінюються.

## Вхід HTTPS

Всі контейнери центру публікуються тільки на loopback (`127.0.0.1`). 
Зовнішній вхід - через Nginx на рівні хоста.

Приклад конфігу з репозиторію:

```bash
# central/nginx/nginx-telemetry.conf
```

Конфіг проксіює на `127.0.0.1:8427` (vmauth) **тільки** маршрути даних:

```text
/v1/traces, /v1/metrics, /v1/logs
/prometheus/api/v1/write
/metrics/api/v1/, /logs/select/, /traces/select/, /profiles/
```

Усе інше - `404`. Службові `/metrics`, `/flags`, `/debug/*` vmauth назовні не виставляються;

Перевірка після установки (з зовнішньої машини):

```bash
curl -s -o /dev/null -w '%{http_code}\n' https://telemetry.example.com/v1/traces   # 401 без токена
curl -s -o /dev/null -w '%{http_code}\n' https://telemetry.example.com/metrics       # 404
```

Авторизація даних - Bearer-токен у `Authorization`; vmauth роутить запит у сховище за токеном (кожен агент пише лише у свій обліковий запис). 
`endpoint` у YAML проєкту - адреса цього входу;

## Порти

| На сервері центру | Адреса | Доступ |
| --- | --- | --- |
| HTTPS-вхід | `443` (хостовий Nginx → `127.0.0.1:8427`) | Публічний, тільки маршрути даних |
| Grafana | `127.0.0.1:3000` | Приватний; доступ - VPN/basic |
| Alertmanager | `127.0.0.1:9093` | Приватний |
| Сховища (vmstorage/vmselect/vminsert, VictoriaLogs, Jaeger) | без публікації, docker-мережа | Приватні |

| На сервері магазину | Адреса | Доступ |
| --- | --- | --- |
| Collector (OTLP) | `127.0.0.1:4318`, для Compat версії ( php <8.0) ще Zipkin `9411` | Приватний |
| RUM gateway / Profile gateway | `127.0.0.1:8081` / `8082` | Приватні |

Центру потрібен тільки вихідний TCP 443 від агентів; вхідного доступу до MySQL/Redis/PHP магазину немає.

## Після установки

1. У `config/alertmanager.yml` замінюємо тестовий приймач на робочий канал сповіщень.
2. Опціонально можна налаштувати резервні копії

## Реєстрація середовища

Далі - [проєктна інструкція](project-installation.md): комплект генерується майстром (`./observability --project <slug>`) або [ручними командами](project-central-manual.md). Slug - 2–48 латинських малих літер/цифр/дефісів, з літери; обліковий запис - вільний числовий ID (1 зайнятий центром). Stage і production - окремі slug та облікові записи.
