# Оновлення центрального сервера

```bash
cd /opt/victoria
git pull --ff-only
```

Ця команда оновлює конфігурації з setup-репозиторію. Окремо встановіть новий runtime-архів із репозиторію вихідного коду за інструкцією в README setup-репозиторію.

Щоб також оновити запущені служби центру:

```bash
./observability render-central &&
docker compose -f compose.central.yaml build alert-sink &&
./observability
```

Оберіть **1. Центр: початкове налаштування та запуск** і підтвердьте дію. Майстер застосує збережений набір Compose-файлів і виведе стан служб.
