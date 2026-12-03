<?php
declare(strict_types=1);

namespace Perspective\Observability {
    function extension_loaded($name) { return true; }
    function register_shutdown_function($callback) { $GLOBALS['shutdown'][] = $callback; }
    function curl_init($url) { return new \stdClass(); }
    function curl_setopt_array($handle, $options) { return true; }
    function curl_exec($handle) { throw new \RuntimeException('Unavailable profile gateway'); }
}
namespace {
    define('EXCIMER_CPU', 1);
    foreach (['CURLOPT_POST', 'CURLOPT_POSTFIELDS', 'CURLOPT_HTTPHEADER', 'CURLOPT_WRITEFUNCTION',
              'CURLOPT_CONNECTTIMEOUT_MS', 'CURLOPT_TIMEOUT_MS', 'CURLOPT_NOSIGNAL'] as $i => $key) {
        if (!defined($key)) { define($key, $i + 1); }
    }
    function check($condition, $message) { if (!$condition) { throw new \RuntimeException($message); } }
    function fault($method) {
        if (!empty($GLOBALS['faults'][$method])) {
            $GLOBALS['faults'][$method]--;
            throw new \RuntimeException('Injected native failure: ' . $method);
        }
    }
    class ExcimerLog {
        public $events;
        public function __construct($events = 0) { $this->events = $events; }
        public function getEventCount() { return $this->events; }
        public function formatCollapsed() { return 'application;work 1'; }
    }
    class ExcimerProfiler {
        public $callback;
        public $stops = 0;
        public function __construct() { $GLOBALS['profiler'] = $this; }
        public function setEventType($type) {}
        public function setPeriod($period) {}
        public function setMaxDepth($depth) {}
        public function setFlushCallback($callback, $events) { $this->callback = $callback; }
        public function clearFlushCallback() { $this->callback = null; }
        public function start() { fault('profiler.start'); }
        public function stop() { $this->stops++; fault('profiler.stop'); }
        public function flush() { fault('profiler.flush'); return new ExcimerLog(); }
    }
    class ExcimerTimer {
        public $callback;
        public $stops = 0;
        public function __construct() { $GLOBALS['timer'] = $this; }
        public function setPeriod($period) {}
        public function setCallback($callback) { $this->callback = $callback; }
        public function start() { fault('timer.start'); }
        public function stop() { $this->stops++; fault('timer.stop'); }
    }
    require (require __DIR__ . '/module-paths.php')['Observability'] . '/Profiler.php';
    use Perspective\Observability\Profiler;
    function state($name) {
        $property = new \ReflectionProperty(Profiler::class, $name);
        if (PHP_VERSION_ID < 80100) { $property->setAccessible(true); }
        return $property->getValue();
    }
    function resetProfiler($faults = []) {
        foreach (['profiler'=>null, 'timer'=>null, 'started'=>0.0, 'retryAt'=>0.0, 'busy'=>false, 'closing'=>false] as $name=>$value) {
            $property = new \ReflectionProperty(Profiler::class, $name);
        if (PHP_VERSION_ID < 80100) { $property->setAccessible(true); }
            $property->setValue(null, $value);
        }
        $GLOBALS['faults'] = $faults;
        $GLOBALS['shutdown'] = [];
        putenv('OBSERVABILITY_PROFILING_ENABLED=true');
        Profiler::register();
    }
    resetProfiler(['profiler.start'=>1]);
    check(state('closing') && !state('busy') && $GLOBALS['profiler']->stops > 0, 'Initialization failure escaped cleanup');
    resetProfiler(['timer.start'=>1]);
    check(state('closing') && $GLOBALS['profiler']->stops > 0, 'Failed timer left profiler running');
    resetProfiler();
    Profiler::register();
    check(count($GLOBALS['shutdown']) === 1, 'Duplicate registration');
    $GLOBALS['faults'] = ['profiler.flush'=>1];
    ($GLOBALS['timer']->callback)();
    check(state('closing') && !state('busy'), 'Timer failure escaped protection');
    resetProfiler();
    ($GLOBALS['profiler']->callback)(new \stdClass());
    check(state('closing'), 'Unexpected native callback type escaped protection');
    resetProfiler();
    $GLOBALS['faults'] = ['profiler.start'=>1];
    ($GLOBALS['profiler']->callback)(new ExcimerLog());
    check(state('closing') && !state('busy'), 'Restart failure escaped protection');
    resetProfiler();
    $GLOBALS['faults'] = ['timer.stop'=>2, 'profiler.stop'=>1];
    ($GLOBALS['shutdown'][0])();
    check(state('closing') && !state('busy') && $GLOBALS['profiler']->stops > 0, 'Shutdown failure skipped profiler cleanup');
    resetProfiler();
    ($GLOBALS['profiler']->callback)(new ExcimerLog(1));
    check(!state('busy') && state('retryAt') > microtime(true), 'Failed export did not release lock and enter backoff');
    ($GLOBALS['shutdown'][0])();
    check(state('closing') && $GLOBALS['profiler']->callback === null, 'Shutdown callback not cleared');
    echo 'PASS profiler: initialization, timer, callback type, restart, shutdown and export failure isolation', PHP_EOL;
}
