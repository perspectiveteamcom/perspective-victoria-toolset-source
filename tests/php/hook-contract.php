<?php
declare(strict_types=1);

// Exercise the wrapper contract without Magento, SDK, or a native extension.
namespace OpenTelemetry\Instrumentation {
    function hook($class, $method, $pre = null, $post = null) {
        $GLOBALS['registered_hooks'][$method] = [$pre, $post];
    }
}
namespace Perspective\ObservabilityOtel {
    function error_log($message) {
        $GLOBALS['log_attempts']++;
        throw new \RuntimeException('Application log handler failed');
    }
}
namespace {
    require (require __DIR__ . '/module-paths.php')['ObservabilityOtel'] . '/Hook.php';
    function check($condition, $message) {
        if (!$condition) { throw new \RuntimeException($message); }
    }
    $GLOBALS['log_attempts'] = 0;
    $original = new \stdClass();
    $original->body = 'original-message';
    $params = [$original, 'original-argument'];
    \Perspective\ObservabilityOtel\Hook::register('Application', 'returning',
        static function () { return ['changed']; }, static function () { return 'changed'; });
    foreach ($GLOBALS['registered_hooks']['returning'] as $callback) {
        check($callback(new \stdClass(), $params, 'original-result', null) === null, 'Hook return value can mutate application execution');
    }
    check($params[0] === $original && $params[1] === 'original-argument', 'Original arguments changed');
    $failure = static function () { throw new \TypeError('Sensitive telemetry detail'); };
    \Perspective\ObservabilityOtel\Hook::register('Application', 'broken', $failure, $failure);
    foreach ($GLOBALS['registered_hooks']['broken'] as $callback) {
        check($callback(new \stdClass(), $params, 'result', new \RuntimeException('business')) === null, 'Exception escaped hook');
    }
    check($GLOBALS['log_attempts'] === 1, 'Telemetry repeatedly invoked a failing application log handler');
    echo 'PASS hook contract: return values discarded; telemetry and logging exceptions isolated', PHP_EOL;
}
