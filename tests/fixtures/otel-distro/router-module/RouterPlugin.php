<?php
namespace Fixture\RouterProbe;

/** Test-only reentrant router call; this plugin adds no instrumentation. */
class RouterPlugin
{
    public function beforeMatch(Router $subject, \Magento\Framework\App\RequestInterface $request): void
    {
        if ($request->getParam('otel_fixture_router_reentry') !== '1' || $request->getParam('otel_fixture_inner_router')) {
            return;
        }
        $request->setParam('otel_fixture_inner_router', true);
        try {
            $subject->match($request);
        } finally {
            $request->setParam('otel_fixture_inner_router', false);
        }
    }
}
