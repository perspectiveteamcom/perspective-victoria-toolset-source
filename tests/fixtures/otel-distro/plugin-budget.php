<?php
namespace Magento\Framework\Interception {
    interface PluginListInterface { public function getPlugin($type, $code); }
}
namespace {
    class BudgetPluginList implements \Magento\Framework\Interception\PluginListInterface {
        public function getPlugin($type, $code) { return new $type(); }
    }
    class BudgetPlugin { public function beforeThing() { return 7; } }
    require '/app/vendor/autoload.php';
    $exporter = new \OpenTelemetry\SDK\Trace\SpanExporter\InMemoryExporter();
    $provider = new \OpenTelemetry\SDK\Trace\TracerProvider(
        new \OpenTelemetry\SDK\Trace\SpanProcessor\SimpleSpanProcessor($exporter));
    $sdkScope = \OpenTelemetry\SDK\Sdk::builder()->setTracerProvider($provider)->buildAndRegisterGlobal();
    \Mumzworld\OpenTelemetry\Instrumentation\Core\PluginInstrumentation::register();
    $tracer = $provider->getTracer('fixture');
    $list = new BudgetPluginList();
    $root = $tracer->spanBuilder('span-budget-root')->startSpan();
    $scope = $root->activate();
    $plugin = $list->getPlugin(BudgetPlugin::class, 'fixture');
    for ($i = 0; $i < 300; ++$i) {
        if ($plugin->beforeThing() !== 7) { throw new \RuntimeException('Plugin return changed'); }
    }
    $scope->detach(); $root->end();
    $root = $tracer->spanBuilder('hook-budget-root')->startSpan();
    $scope = $root->activate();
    for ($i = 0; $i < 260; ++$i) {
        $name = 'BudgetPlugin'.$i;
        eval('class '.$name.' { public function beforeThing() { return 7; } }');
        if ($list->getPlugin($name, 'fixture')->beforeThing() !== 7) {
            throw new \RuntimeException('Plugin return changed');
        }
    }
    $scope->detach(); $root->end();
    $spans = $exporter->getSpans();
    $roots = [];
    foreach ($spans as $span) {
        if (in_array($span->getName(), ['span-budget-root', 'hook-budget-root'], true)) {
            $roots[$span->getName()] = $span;
        }
    }
    if (count($roots) !== 2 || $roots['span-budget-root']->getAttributes()->get('magento.plugin.spans_truncated') !== true
        || $roots['hook-budget-root']->getAttributes()->get('magento.plugin.hooks_truncated') !== true) {
        throw new \RuntimeException('Plugin budget truncation was not recorded');
    }
    $counts = [];
    foreach ($spans as $span) {
        if ($span->getInstrumentationScope()->getName() === 'io.opentelemetry.contrib.php.magento.plugin') {
            $counts[$span->getTraceId()] = ($counts[$span->getTraceId()] ?? 0) + 1;
        }
    }
    if (($counts[$roots['span-budget-root']->getTraceId()] ?? 0) !== 256
        || ($counts[$roots['hook-budget-root']->getTraceId()] ?? 0) > 256) {
        throw new \RuntimeException('Plugin budget was not enforced');
    }
    $sdkScope->detach();
    echo "PASS plugin budgets\n";
}
