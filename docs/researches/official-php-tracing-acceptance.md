# Проверка официальной PHP-инструментации на Magento

Проверяем OpenTelemetry PHP Distro **0.7.1**, официальный
`open-telemetry/opentelemetry-auto-magento2` **0.1.0**, Collector **0.165.0** и
VictoriaTraces **0.13.0**. Distro и Magento-пакет — разные компоненты: установка
первого сама по себе не добавляет Magento- или Redis-интеграцию.

Для Magento-пакета тест дополнительно устанавливает SDK, согласованные с Distro
API/context и `nyholm/psr7-server`. Последний класс используется Magento-пакетом,
но не указан в его runtime-зависимостях версии 0.1.0. Сам vendor-код не изменяется.

Включён штатный `OTEL_PHP_SCOPED_DEPS_BRIDGE_ENABLED=true`, чтобы приложение и
Distro использовали общий контекст. Для CLI установки и контрольного запуска без
расширения задаются `OTEL_PHP_AUTOLOAD_ENABLED=false` и
`OTEL_PHP_DISABLED_INSTRUMENTATIONS=magento2`. Одного первого флага недостаточно
для безопасного Composer autoload этого Magento-пакета без расширения.

Команды проверки и staging приведены в [инструкции по установке](../confluence/devops/project-instance/project-shell-manager.md).

Официальные источники: [Distro 0.7.1](https://github.com/open-telemetry/opentelemetry-php-distro/releases/tag/v0.7.1),
[настройки этого тега](https://github.com/open-telemetry/opentelemetry-php-distro/blob/v0.7.1/docs/reference/configuration.md),
[Magento auto-instrumentation](https://github.com/opentelemetry-php/contrib-auto-magento2).
