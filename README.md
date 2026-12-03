# Вихідний код інструментів Perspective Victoria

У цьому репозиторії зберігається вихідний код майстра налаштування, агентів для серверів магазинів та інструментів для збірки релізів. Конфігурація центрального сервера й інструкції зі встановлення розміщені в [репозиторії налаштування Perspective Victoria](https://github.com/perspectiveteamcom/perspective-victoria-setup#readme).

## Релізи

Тег версії, наприклад `v0.1.0`, запускає збірку. GitHub Actions запускає тести Go, збирає два архіви для Linux, перевіряє їхні контрольні суми й додає файли до [релізу на GitHub](https://github.com/perspectiveteamcom/perspective-victoria-toolset-source/releases).

| Файл | Призначення |
| --- | --- |
| `observability-runtime-linux-amd64.tar.gz` | Комплект для центрального сервера на x86-64 |
| `observability-runtime-linux-arm64.tar.gz` | Комплект для центрального сервера на ARM64 |
| `SHA256SUMS` | Контрольні суми обох архівів |

Визначення Compose, конфігурація та приклади зберігаються в репозиторії налаштування. Архіви містять скомпільовані програми й файли, потрібні для їхньої роботи.

## Розробка й тестування

Використовуйте версію Go, зазначену в [go.mod](go.mod). Запускайте тести з кореня репозиторію.

```sh
go test ./...
(cd project/agent/host && go test ./...)
(cd project/agent/profile-gateway && go test ./...)
```

Щоб перевірити збірку релізу локально, виконайте `go run ./cmd/package-release --output dist-runtime`.

Для інтеграційних тестів розпакуйте архів в окрему копію репозиторію налаштування й задайте `VICTORIA_TEST_INSTALLATION=/absolute/path/to/setup-checkout` під час запуску `go test ./...`. Ці тести використовують конфігурацію та допоміжні програми з цієї копії. Збірка релізу й модульні тести працюють у репозиторії вихідного коду окремо.

| Шлях | Вміст |
| --- | --- |
| `cmd/observability`, `internal/` | CLI центрального сервера, майстер налаштування й генератор комплектів проєктів |
| `project/agent/` | Майстер для серверів магазинів, програма запуску та шлюзи телеметрії |
| `cmd/alert-sink/` | Вихідний код центрального приймача сповіщень |
| `cmd/package-release/` | Збірка архівів релізу |
| `docs/` | Архітектура, нотатки щодо реалізації та довідка для адміністраторів |

Дивіться [архітектуру](docs/confluence/common/architecture.md), [довідку майстра](docs/confluence/devops/central-instance/shell-manager.md) та [інструкцію зі встановлення на сервері магазину](docs/confluence/devops/project-installation/project-installation.md).
