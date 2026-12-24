# Майстер native-сервера проєкту

Розпакуйте перевірений архів на сервері магазину. У каталозі `agent/` запустіть майстер.

```bash
sudo ./observability-agent setup
```

| Операція | Команда з каталогу агентів |
| --- | --- |
| Обрати параметри, налаштувати служби та перевірити PHP-FPM | `sudo ./observability-agent setup --prepare` |
| Після встановлення пакетів Composer підключити Magento | `sudo ./observability-agent setup --finish` |
| Підключити вже розгорнутий Magento без повторної збірки | `sudo ./observability-agent setup --finish --skip-magento` |
| Налаштувати [метрики Magento cron](mysql-monitoring.md#метрики-magento-cron) на чинному сервері (пункт 8) | `sudo ./observability-agent setup --cron-metrics` |
| Перевірити стан служб, PHP та джерел метрик | `sudo ./observability-agent setup --check` |
| Оновити фільтри трас і конфігурацію PHP | `sudo ./observability-agent setup --refresh-traces` |
| Зібрати інвентаризацію для планування міграції | `./observability-agent setup --inventory > inventory.json` |
| Переглянути незавершені транзакції | `sudo ./observability-agent setup --recovery-report` |
| Відновити незавершену транзакцію після перевірки журналу | `sudo ./observability-agent setup --recover` |
| Переглянути файли та служби перед деінсталяцією | `sudo ./observability-agent uninstall-plan` |

Після підготовки виконайте показану команду Composer від користувача Magento. Завершення можна запустити з постійного каталогу `agent_root`. Налаштування та резервні копії зберігаються в `/var/lib/observability-setup/<project>/`.
