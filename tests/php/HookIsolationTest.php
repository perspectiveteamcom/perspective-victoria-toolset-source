<?php
declare(strict_types=1);

use Perspective\ObservabilityOtel\Hook;
use PHPUnit\Framework\TestCase;

final class ObservabilityHookTarget
{
    public function result(string $value): string { return $value; }
    public function failure(Throwable $error): void { throw $error; }
    public function observed(string $value): string { return $value; }
}

final class HookIsolationTest extends TestCase
{
    public function testCallbackReturnValuesCannotChangeApplicationArgumentsOrResult(): void
    {
        Hook::register(ObservabilityHookTarget::class, 'observed',
            pre: static function (): array { return ['telemetry-replacement']; },
            post: static function (): string { return 'telemetry-replacement'; });
        self::assertSame('application-value', (new ObservabilityHookTarget())->observed('application-value'));
    }

    public function testTelemetryExceptionsPreserveApplicationResultAndException(): void
    {
        $log = tempnam(sys_get_temp_dir(), 'observability-hook-');
        $previous = ini_set('error_log', $log);
        set_error_handler(static function (int $severity, string $message): never {
            throw new ErrorException($message, 0, $severity);
        });
        try {
            $broken = static function (): never { throw new TypeError('isolated telemetry failure'); };
            Hook::register(ObservabilityHookTarget::class, 'result', pre: $broken, post: $broken);
            Hook::register(ObservabilityHookTarget::class, 'failure', pre: $broken, post: $broken);
            $target = new ObservabilityHookTarget();
            self::assertSame('application-result', $target->result('application-result'));
            $original = new RuntimeException('application exception');
            try {
                $target->failure($original);
                self::fail('Application exception was swallowed');
            } catch (RuntimeException $caught) {
                self::assertSame($original, $caught);
            }
            self::assertSame(1, substr_count(file_get_contents($log), 'Perspective_ObservabilityOtel callback skipped'));
            self::assertStringNotContainsString('isolated telemetry failure', file_get_contents($log));
        } finally {
            restore_error_handler();
            ini_set('error_log', $previous);
            unlink($log);
        }
    }
}
