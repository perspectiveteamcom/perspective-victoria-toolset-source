<?php
namespace Fixture\RouterProbe;
class Router implements \Magento\Framework\App\RouterInterface {
    public function __construct(private \Magento\Framework\App\ResourceConnection $resource) {}
    public function match(\Magento\Framework\App\RequestInterface $request) {
        $count = (int)$request->getParam('otel_fixture_queries', 6);
        if ($count < 6 || $count > 6100) { $count = 6; }
        $marker = $request->getParam('otel_fixture_inner_router') ? 900008 : 900001;
        for ($i=0; $i<$count; ++$i) { $this->resource->getConnection()->query('SELECT ' . $marker); }
        if ($request->getParam('otel_fixture_nested') === '1') {
            $this->resource->getConnection()->query('SELECT 900002');
        }
        return null;
    }
}
