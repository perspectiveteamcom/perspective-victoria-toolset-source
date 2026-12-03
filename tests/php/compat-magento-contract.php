<?php
declare(strict_types=1);
// Reflection/XSD only. No ObjectManager, application bootstrap, configuration or DB.
putenv('OTEL_PHP_AUTOLOAD_ENABLED=false');
$vendor = getenv('MAGENTO_VENDOR');
if (!$vendor) { throw new RuntimeException('Set MAGENTO_VENDOR to read-only Magento dependencies'); }
$loader = require $vendor . '/autoload.php';
$modules = require __DIR__ . '/module-paths.php';
foreach ($modules as $name => $path) { $loader->addPsr4('Perspective\\' . $name . '\\', $path . '/'); }
libxml_set_external_entity_loader([new Magento\Framework\Config\Dom\UrnResolver(), 'registerEntityLoader']);
$schemas = [
    'di.xml' => $vendor . '/magento/framework/ObjectManager/etc/config.xsd',
    'module.xml' => $vendor . '/magento/framework/Module/etc/module.xsd',
    'events.xml' => $vendor . '/magento/framework/Event/etc/events.xsd',
    'crontab.xml' => $vendor . '/magento/module-cron/etc/crontab.xsd',
    'cron_groups.xml' => $vendor . '/magento/module-cron/etc/cron_groups.xsd',
];
foreach ($schemas as $name=>$schema) {
    $document = new DOMDocument();
    $document->load($modules['ObservabilityCompat'] . '/etc/' . $name);
    if (!$document->schemaValidate($schema)) { throw new RuntimeException('Invalid XML: ' . $name); }
}
$di = simplexml_load_file($modules['ObservabilityCompat'] . '/etc/di.xml');
$count = 0;
foreach ($di->type as $type) {
    $subject = new ReflectionClass((string) $type['name']);
    if ($subject->isFinal()) { throw new RuntimeException('Final target class'); }
    foreach ($type->plugin as $entry) {
        $plugin = new ReflectionClass((string) $entry['type']);
        foreach ($plugin->getMethods(ReflectionMethod::IS_PUBLIC) as $method) {
            if (!preg_match('/^(before|around|after)(.+)$/D', $method->getName(), $match)) { continue; }
            $target = $subject->getMethod(lcfirst($match[2]));
            if (!$target->isPublic() || $target->isFinal() || $target->isStatic() || $target->returnsReference()) {
                throw new RuntimeException('Unsupported intercepted method: ' . $target->getName());
            }
            foreach ($target->getParameters() as $parameter) {
                if ($parameter->isPassedByReference()) { throw new RuntimeException('Reference parameter requires explicit handling'); }
            }
            $count++;
        }
    }
}
if ($count !== 15) { throw new RuntimeException('Unexpected interception surface: ' . $count); }
echo 'PASS compat Magento declarations: five XSDs, ' . $count . " public methods, no final/static/reference targets; application not booted\n";
