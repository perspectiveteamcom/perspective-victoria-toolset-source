<?php
declare(strict_types=1);

// Fault injection at the telemetry boundary, with no Magento or SDK installation.
namespace OpenTelemetry\Instrumentation {
    function hook($class, $method, $pre = null, $post = null) {
        $GLOBALS['hooks'][$class . '::' . $method] = [$pre, $post];
    }
}
namespace OpenTelemetry\Context {
    class Context {
        public static function storage() { return $GLOBALS['storage']; }
        public static function getCurrent() { return self::storage()->current; }
    }
}
namespace OpenTelemetry\API\Trace {
    class SpanKind { const KIND_INTERNAL = 1, KIND_CONSUMER = 2, KIND_PRODUCER = 3; }
    class StatusCode { const STATUS_ERROR = 'error'; }
}
namespace OpenTelemetry\API {
    class Globals {
        public static function tracerProvider() { return $GLOBALS['provider']; }
        public static function meterProvider() { return $GLOBALS['provider']; }
        public static function loggerProvider() { return $GLOBALS['provider']; }
        public static function propagator() { return new class {
            public function extract($headers) { $GLOBALS['extracted'] = $headers; return 'incoming-parent'; }
        }; }
    }
}
namespace OpenTelemetry\API\Instrumentation {
    class CachedInstrumentation {
        public function __construct(...$args) {}
        public function tracer() { return new \TestTracer(); }
        public function meter() { return new \TestMeter(); }
        public function logger() { return new class {
            public function logRecordBuilder() { return new \TestLog(); }
        }; }
    }
}
namespace {
    function check($condition, $message) { if (!$condition) { throw new \RuntimeException($message); } }
    class TestStorage {
        public $current = 'application-parent';
        public function attach($context) {
            $scope = new TestScope($this, $this->current, $context);
            $this->current = $context;
            return $scope;
        }
    }
    class TestScope {
        public function __construct(public $storage, public $parent, public $context) {}
        public function detach() {
            check($this->storage->current === $this->context, 'Detached another operation scope');
            $this->storage->current = $this->parent;
        }
    }
    class TestSpan {
        public $ends = 0;
        public $status;
        public $attributes = [];
        public function __construct(public $name) {}
        public function storeInContext($context) { return $this; }
        public function setStatus($status) { $this->status = $status; return $this; }
        public function setAttribute($key, $value) { $this->attributes[$key] = $value; return $this; }
        public function end() { $this->ends++; }
    }
    class TestTracer {
        public function spanBuilder($name) { return new class($name) {
            public function __construct(public $name) {}
            public function setSpanKind($kind) { return $this; }
            public function setAttribute($key, $value) { return $this; }
            public function setParent($parent) { return $this; }
            public function startSpan() {
                if ($GLOBALS['fail_start']) { throw new \RuntimeException('Telemetry span failed'); }
                $span = new TestSpan($this->name);
                $GLOBALS['spans'][] = $span;
                return $span;
            }
        }; }
    }
    class TestMeter {
        public function createCounter($name) { return new class {
            public function add($value, $attributes) { $GLOBALS['job_counts'][] = $attributes; }
        }; }
    }
    class TestLog {
        public $body;
        public function setBody($body) { $this->body = $body; return $this; }
        public function setSeverityNumber($value) { return $this; }
        public function setAttribute($key, $value) { return $this; }
        public function emit() { $GLOBALS['logs'][] = $this->body; }
    }
    function invoke($key, $object, $params, $business) {
        [$pre, $post] = $GLOBALS['hooks'][$key];
        $result = null; $error = null;
        if ($pre) { check($pre($object, $params) === null, 'Pre-hook replaced application parameters'); }
        try { return $result = $business(...$params); }
        catch (\Throwable $caught) { $error = $caught; throw $caught; }
        finally {
            if ($post) { check($post($object, $params, $result, $error) === null, 'Post-hook replaced application result'); }
        }
    }
    $GLOBALS['storage'] = new TestStorage();
    $GLOBALS['provider'] = new class {
        public $flushes = 0;
        public function forceFlush() { $this->flushes++; }
    };
    $GLOBALS['fail_start'] = false;
    $GLOBALS['spans'] = $GLOBALS['job_counts'] = $GLOBALS['logs'] = [];
    $module = (require __DIR__ . '/module-paths.php')['ObservabilityOtel'];
    require $module . '/Hook.php';
    require $module . '/Instrumentation.php';
    \Perspective\ObservabilityOtel\Instrumentation::register();
    $publish = 'Magento\\Framework\\Amqp\\Exchange::enqueue';
    $consume = 'Magento\\Framework\\MessageQueue\\Consumer::dispatchMessage';
    $exchange = new \stdClass();
    $envelope = new class {
        public $body = 'original business payload';
        public $properties = ['topic_name' => 'inventory.sync', 'application_headers' => ['traceparent' => 'incoming']];
        public function getProperties() { return $this->properties; }
    };
    $snapshot = serialize($envelope->properties);
    $result = new \stdClass();
    $actual = invoke($publish, $exchange, ['inventory.sync', $envelope], function ($topic, $received) use ($envelope, $result) {
        check($received === $envelope, 'Producer replaced the envelope');
        check($topic === 'inventory.sync', 'Producer replaced the topic');
        return $result;
    });
    check($actual === $result, 'Publish result identity changed');
    check(serialize($envelope->properties) === $snapshot && $envelope->body === 'original business payload', 'Business message mutated');
    check($GLOBALS['provider']->flushes === 0, 'Publisher synchronously flushed telemetry');
    check($GLOBALS['storage']->current === 'application-parent', 'Producer scope leaked');
    invoke($consume, new \stdClass(), [$envelope], static function () { return true; });
    check($GLOBALS['extracted'] === $envelope->properties['application_headers'], 'Existing incoming context not read');
    check(serialize($envelope->properties) === $snapshot, 'Consumer changed message headers');
    check($GLOBALS['provider']->flushes === 3, 'Consumer did not flush completed job');
    invoke($publish, $exchange, ['outer', $envelope], function () use ($publish, $exchange, $envelope) {
        $parent = $GLOBALS['storage']->current;
        $GLOBALS['fail_start'] = true;
        invoke($publish, $exchange, ['inner', $envelope], static function () { return 'inner-result'; });
        $GLOBALS['fail_start'] = false;
        check($GLOBALS['storage']->current === $parent && $parent->ends === 0, 'Failed nested hook stole enclosing span');
    });
    check($GLOBALS['storage']->current === 'application-parent', 'Nested producer scope leaked');
    foreach ($GLOBALS['spans'] as $span) { check($span->ends === 1, 'Span ended incorrectly'); }
    $businessError = new \LogicException('Original business failure');
    try {
        invoke($publish, $exchange, ['failure', $envelope], static function () use ($businessError) { throw $businessError; });
        throw new \RuntimeException('Business exception was swallowed');
    } catch (\LogicException $error) { check($error === $businessError, 'Original exception replaced'); }
    check(end($GLOBALS['spans'])->status === 'error', 'Business error not observed');
    $message = 'person@example.invalid token=private-value';
    $context = ['customer' => new \stdClass()];
    $logger = new class { public function getName() { return 'application'; } };
    invoke('Monolog\\Logger::addRecord', $logger, [400, $message, $context], function ($level, $body, $data) use ($message, $context) {
        check($body === $message && $data === $context && $level === 400, 'Application log arguments changed');
    });
    check($GLOBALS['logs'] === ['[email] token=[redacted]'], 'Exported log not redacted');
    echo 'PASS instrumentation: original messages/results/exceptions, incoming context, nested hook failure, flush scope and log isolation', PHP_EOL;
}
