# Оновлення центрального сервера

## Правила Grafana на наявному сервері

Для оновлення обробки помилок Grafana достатньо бінарника `observability` з релізу, що містить цю зміну. Конфігурація нового збору метрик і центральне правило входять до бінарника. Можна залишити поточні файли setup та агентів магазинів. Перед оновленням перевірте [маршрут для чергових](grafana-slack.md#збої-обчислення-правил).

Задайте змінну `TAG` із тегом опублікованого релізу. У каталозі `base` мають бути архіви та `SHA256SUMS`. Приклад нижче використовує GitHub Releases. Для приватного репозиторію використайте свій авторизований спосіб завантаження або внутрішнє дзеркало.

```bash
(
  set -eu
  cd /opt/victoria
  case "$(uname -m)" in
    x86_64) arch=amd64 ;;
    aarch64|arm64) arch=arm64 ;;
    *) exit 1 ;;
  esac
  base="https://github.com/perspectiveteamcom/perspective-victoria-toolset-source/releases/download/${TAG:?Задайте тег релізу}"
  archive="observability-runtime-linux-$arch.tar.gz"
  tmp=$(mktemp -d)
  (
    cd "$tmp"
    wget "$base/$archive" "$base/SHA256SUMS"
    awk -v file="$archive" '$2 == file' SHA256SUMS | sha256sum --strict --check
    tar -xzf "$archive" observability
  )
  cp -p observability "$tmp/observability.previous"
  cp -a config/scrape-central.json config/grafana-central "$tmp/"
  printf 'Резервна копія та архів у %s\n' "$tmp"
  install -m 0755 "$tmp/observability" ./observability
  ./observability alerts --active --restart
)
```

Команда читає збережений список активних комплектів, оновлює правила та перезапускає `vmagent` і `grafana-server` центру. Вона не змінює політики сповіщень у Grafana. Перевірте, що в **Alert rules** є одне правило **Observability · Central → Central monitoring check failures** із періодом очікування **5m**. У **Explore → Operations Metrics** запит `up{job="grafana-alerting"}` має повернути `1` після перших зборів.

## Загальне оновлення стеку

1. Якщо реліз потребує нових файлів setup, оновіть конфігурацію в `/opt/victoria` зі збереженням локальних змін. Для інсталяцій із Git можна виконати `git pull --ff-only`.
2. Встановіть архів потрібного релізу за [інструкцією репозиторію налаштування](https://github.com/perspectiveteamcom/perspective-victoria-setup#readme). Архів оновлює CLI, допоміжні бінарники й ресурси. Для оновлення встановлених на VPS агентів потрібен окремий крок на відповідному сервері.
3. Якщо оновили бінарник `alert-sink`, перебудуйте його образ.

   ```bash
   docker compose -f compose.central.yaml build alert-sink
   ```

4. Запустіть `./observability` і виберіть **1. Центр: початкове налаштування та запуск**. Майстер застосує збережений список активних комплектів, оновить конфігурації спільних служб і покаже стан контейнерів.

`render-central` генерує базовий Compose з шаблона й записує його поверх наявного файла. Якщо маєте локальні правки, збережіть і порівняйте їх перед повторною генерацією.

Після оновлення перевірте стан центральних служб у майстрі, відкрийте Grafana й перевірте свіжі дані підключеного проєкту. Для ручних команд Compose використовуйте [повний список файлів](shell-manager.md#повний-набір-compose-файлів).
