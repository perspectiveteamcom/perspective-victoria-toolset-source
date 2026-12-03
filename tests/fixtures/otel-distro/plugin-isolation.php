<?php
namespace Magento\Framework\Interception {
    interface PluginListInterface { public function getPlugin($type, $code); }
}
namespace {
    class FixturePluginList implements \Magento\Framework\Interception\PluginListInterface {
        public function getPlugin($type, $code) { return new FixturePlugin(); }
    }
    class FixturePlugin {
        public function beforeThing($mode) {
            if ($mode === 'throw') { throw new \RuntimeException('fixture-plugin-error'); }
            if ($mode === 'outer') { $this->beforeThing('inner'); }
            if ($mode === 'fiber') { \Fiber::suspend(); }
            return 7;
        }
    }
    require '/app/vendor/autoload.php';
    $exporter = new \OpenTelemetry\SDK\Trace\SpanExporter\InMemoryExporter();
    $provider = new \OpenTelemetry\SDK\Trace\TracerProvider(
        new \OpenTelemetry\SDK\Trace\SpanProcessor\SimpleSpanProcessor($exporter));
    $sdkScope = \OpenTelemetry\SDK\Sdk::builder()->setTracerProvider($provider)->buildAndRegisterGlobal();
    \Mumzworld\OpenTelemetry\Instrumentation\Core\PluginInstrumentation::register();
    $sdkContext = \OpenTelemetry\Context\Context::getCurrent();
    $tracer = $provider->getTracer('fixture');
    $root = $tracer->spanBuilder('fixture-root')->startSpan();
    $scope = $root->activate();
    $plugin = (new FixturePluginList())->getPlugin('fixture', 'plugin');
    if ((new FixturePlugin())->beforeThing('normal') !== 7) {
        throw new \RuntimeException('Direct method return value changed');
    }
    if ($plugin->beforeThing('normal') !== 7 || $plugin->beforeThing('outer') !== 7) {
        throw new \RuntimeException('Plugin return value changed');
    }
    try { $plugin->beforeThing('throw'); throw new \LogicException('Expected plugin failure'); }
    catch (\RuntimeException $error) {
        if ($error->getMessage() !== 'fixture-plugin-error') { throw $error; }
    }
    $scope->detach();
    $root->end();
    $run = static function () use ($plugin, $tracer, $sdkContext) {
        $initial = $sdkContext->activate();
        $root = $tracer->spanBuilder('fiber-root')->startSpan();
        $scope = $root->activate();
        try { $plugin->beforeThing('fiber'); }
        finally { $scope->detach(); $root->end(); $initial->detach(); }
    };
    $fibers = [new \Fiber($run), new \Fiber($run)];
    foreach ($fibers as $fiber) { $fiber->start(); }
    foreach ($fibers as $fiber) { $fiber->resume(); }
    $spans = array_values(array_filter($exporter->getSpans(), static fn($span) =>
        $span->getInstrumentationScope()->getName() === 'io.opentelemetry.contrib.php.magento.plugin'));
    $enabled = getenv('OTEL_MAGENTO_PLUGIN_INSTRUMENTATION') === 'true';
    if (count($spans) !== ($enabled ? 6 : 0)) {
        throw new \RuntimeException('Unexpected plugin span count: '.count($spans));
    }
    if ($enabled) {
        $errors = array_filter($spans, static fn($span) => $span->getStatus()->getCode() === 'Error');
        if (count($errors) !== 1) { throw new \RuntimeException('Plugin error status was not preserved'); }
    }
    $sdkScope->detach();
    echo "PASS plugin isolation\n";
}
