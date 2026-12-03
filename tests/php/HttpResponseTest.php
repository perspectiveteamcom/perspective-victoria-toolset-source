<?php
declare(strict_types=1);

use Magento\Framework\App\Http;
use Magento\Framework\App\Response\Http as StorefrontResponse;
use Magento\Framework\App\Response\HttpInterface;
use Magento\Framework\Webapi\Rest\Response as RestResponse;
use OpenTelemetry\Context\Context;
use OpenTelemetry\SDK\Sdk;
use OpenTelemetry\SDK\Trace\SpanExporter\InMemoryExporter;
use OpenTelemetry\SDK\Trace\SpanProcessor\SimpleSpanProcessor;
use OpenTelemetry\SDK\Trace\TracerProvider;
use PHPUnit\Framework\TestCase;

/** Executes the real Http::launch() and extension hooks with isolated dependencies. */
final class HttpResponseTest extends TestCase
{
    public function testResponseContractsAndDeferredRestErrors(): void
    {
        self::assertTrue(extension_loaded('opentelemetry'));
        $_SERVER = array_merge($_SERVER, [
            'REQUEST_METHOD' => 'GET', 'REQUEST_URI' => '/rest/V1/verification',
            'SCRIPT_NAME' => '/index.php', 'SERVER_PROTOCOL' => 'HTTP/1.1',
            'SERVER_NAME' => 'verification.invalid', 'SERVER_PORT' => '80',
            'HTTP_HOST' => 'verification.invalid',
        ]);
        $exporter = new InMemoryExporter();
        $provider = TracerProvider::builder()->addSpanProcessor(new SimpleSpanProcessor($exporter))->build();
        $globals = Sdk::builder()->setTracerProvider($provider)->setAutoShutdown(false)->buildAndRegisterGlobal();
        $context = Context::getCurrent();
        try {
            foreach ([StorefrontResponse::class, HttpInterface::class, RestResponse::class] as $responseClass) {
                foreach ([200, 401, 404, 500] as $finalStatus) {
                    $status = $responseClass === RestResponse::class ? 200 : $finalStatus;
                    $response = $this->createStub($responseClass);
                    $response->method('getHttpResponseCode')->willReturnCallback(static function () use (&$status): int { return $status; });
                    $response->method('sendResponse')->willReturnCallback(static function () use (&$status, $finalStatus): void { $status = $finalStatus; });
                    $exporter->getStorage()->exchangeArray([]);
                    self::assertSame($response, $this->application($response)->launch());
                    self::assertSame($context, Context::getCurrent(), 'Launch leaked an active scope');
                    if ($responseClass === RestResponse::class) {
                        self::assertCount(0, $this->serverSpans($exporter), 'REST span ended before rendering');
                    }
                    $response->sendResponse();
                    $spans = $this->serverSpans($exporter);
                    self::assertCount(1, $spans, 'Request must produce exactly one completed server span');
                    self::assertSame($finalStatus, $spans[0]->getAttributes()->get('http.response.status_code'));
                    self::assertSame($finalStatus >= 500 ? 'Error' : 'Unset', $spans[0]->getStatus()->getCode());
                    self::assertSame($context, Context::getCurrent());
                    $response->sendResponse();
                    self::assertCount(1, $this->serverSpans($exporter), 'Response hook ended the request twice');
                }
            }
            // An application exception must remain the same object; the null hook
            // return value must still close its server span without a TypeError.
            $exception = new RuntimeException('intentional isolated test exception');
            $exporter->getStorage()->exchangeArray([]);
            try {
                $this->application($exception)->launch();
                self::fail('Application exception was swallowed');
            } catch (RuntimeException $caught) {
                self::assertSame($exception, $caught);
            }
            $spans = $this->serverSpans($exporter);
            self::assertCount(1, $spans);
            self::assertSame('Error', $spans[0]->getStatus()->getCode());
            self::assertSame($context, Context::getCurrent());

            // Header propagation accepts the interface and preserves carrier identity.
            $carrier = $this->createMock(HttpInterface::class);
            $carrier->expects(self::once())->method('setHeader')->with('x-verification', 'ok');
            $original = $carrier;
            OpenTelemetry\Contrib\Instrumentation\Magento2\ResponsePropagationSetter::getInstance()->set($carrier, 'x-verification', 'ok');
            self::assertSame($original, $carrier);
        } finally {
            $globals->detach();
            $provider->shutdown();
        }
    }

    private function serverSpans(InMemoryExporter $exporter): array
    {
        return array_values(array_filter($exporter->getSpans(), static fn ($span): bool => $span->getKind() === 2));
    }

    private function application(HttpInterface|Throwable $result): Http
    {
        $front = $this->createStub(Magento\Framework\App\FrontControllerInterface::class);
        if ($result instanceof Throwable) {
            $front->method('dispatch')->willThrowException($result);
        } else {
            $front->method('dispatch')->willReturn($result);
        }
        $objects = $this->createStub(Magento\Framework\ObjectManagerInterface::class);
        $objects->method('get')->willReturn($front);
        $areas = $this->createStub(Magento\Framework\App\AreaList::class);
        $areas->method('getCodeByFrontName')->willReturn('webapi_rest');
        $request = $this->createStub(Magento\Framework\App\Request\Http::class);
        $request->method('getFrontName')->willReturn('rest');
        $request->method('isHead')->willReturn(false);
        $config = $this->createStub(Magento\Framework\ObjectManager\ConfigLoaderInterface::class);
        $config->method('load')->willReturn([]);
        return new Http(
            $objects, $this->createStub(Magento\Framework\Event\Manager::class), $areas, $request,
            $this->createStub(StorefrontResponse::class), $config,
            $this->createStub(Magento\Framework\App\State::class),
            $this->createStub(Magento\Framework\Registry::class),
            $this->createStub(Magento\Framework\App\ExceptionHandlerInterface::class),
        );
    }
}
