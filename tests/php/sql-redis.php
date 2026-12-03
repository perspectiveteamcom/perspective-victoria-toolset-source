<?php
declare(strict_types=1);
// Composer fixture packages intentionally omit Magento implementation classes.
if (!class_exists('Magento\\Framework\\Component\\ComponentRegistrar', false)) {
    class VerificationRegistrar { const MODULE = 'module'; public static function register(...$args): void {} }
    class_alias(VerificationRegistrar::class, 'Magento\\Framework\\Component\\ComponentRegistrar');
}
putenv('OTEL_PHP_AUTOLOAD_ENABLED=false');
putenv('OTEL_PHP_INSTRUMENTATION_PDO_DISTRIBUTE_STATEMENT_TO_LINKED_SPANS=true');
$loader = require getenv('TELEMETRY_VENDOR') . '/autoload.php';
$module = (require __DIR__ . '/module-paths.php')['ObservabilityOtel'];
$loader->addPsr4('Perspective\\ObservabilityOtel\\', $module, true);
use Perspective\ObservabilityOtel\SqlNormalizer;
use Perspective\ObservabilityOtel\SqlSpanExporter;
use Perspective\ObservabilityOtel\RedisInstrumentation;
use OpenTelemetry\SDK\Trace\SpanExporter\InMemoryExporter;
use OpenTelemetry\SDK\Trace\SpanProcessor\SimpleSpanProcessor;
use OpenTelemetry\SDK\Trace\TracerProvider;
use OpenTelemetry\SDK\Sdk;
function check($ok, $message) { if (!$ok) { throw new RuntimeException($message); } }
$cases = [
    "SELECT * FROM `catalog_product_entity` WHERE sku='private-sku' AND entity_id IN (1,2,3) /* private-comment */" => ['SELECT','catalog_product_entity'],
    'UPDATE inventory_stock SET qty=1.3e-2 WHERE sku=:sku' => ['UPDATE','inventory_stock'],
    "SELECT * FROM table_name WHERE token=0xFAE12 AND email=\"private@example.com\"" => ['SELECT','table_name'],
    "SELECT 'escaped\\'secret', 'doubled''secret' FROM `catalog_product_entity`" => ['SELECT','catalog_product_entity'],
    "SELECT * FROM db_name.table_name WHERE id=123 # secret\n LIMIT 99" => ['SELECT','db_name.table_name'],
];
foreach ($cases as $sql => [$operation,$table]) {
    $result = SqlNormalizer::normalize($sql);
    check(($result['db.operation.name'] ?? '') === $operation && ($result['db.collection.name'] ?? '') === $table, 'SQL shape/table missing for '.$operation.' '.$table.': '.json_encode($result));
    check(!preg_match('/private|secret|123|FAE12|1\.3e|:sku|99/', $result['db.query.normalized']), 'Literal or comment leaked');
}
foreach (["SELECT 'unfinished", "SELECT /* unfinished", "SET PASSWORD = 'private'", str_repeat('a',65537)] as $sql) {
    check(SqlNormalizer::normalize($sql) === [], 'Unsafe/unbounded SQL must be omitted');
}
$memory = new InMemoryExporter();
$exporter = new SqlSpanExporter($memory);
$provider = TracerProvider::builder()->addSpanProcessor(new SimpleSpanProcessor($exporter))->build();
$globals = Sdk::builder()->setTracerProvider($provider)->setAutoShutdown(false)->buildAndRegisterGlobal();
$root = $provider->getTracer('verification')->spanBuilder('GET verification')->startSpan();
$scope = $root->activate();
try {
    // Real PDO, real extension hooks and SDK: query content, results and exceptions.
    $db = new PDO('sqlite::memory:');
    $db->exec('CREATE TABLE inventory_stock (sku TEXT, qty INTEGER)');
    $insert = $db->prepare('INSERT INTO inventory_stock (sku,qty) VALUES (?,?)');
    check($insert->execute(['private-sku',19]), 'Execute result changed');
    $query = $db->prepare('SELECT qty FROM inventory_stock WHERE sku=?');
    $query->execute(['private-sku']);
    check($query->fetchAll(PDO::FETCH_COLUMN) === [19], 'Fetch result changed');
    try { $db->query('SELECT missing_column FROM inventory_stock'); throw new RuntimeException('Exception swallowed'); }
    catch (PDOException $expected) {}
    RedisInstrumentation::register();
    if (getenv('TEST_REDIS_HOST')) {
        $redis = new Redis(); $redis->connect(getenv('TEST_REDIS_HOST'),6379);
        check($redis->set('private-redis-key','private-redis-value') === true, 'Redis result changed');
        check($redis->get('private-redis-key') === 'private-redis-value', 'Redis GET changed');
        // Credis with the real phpredis client must yield ONE logical command span.
        require getenv('CREDIS_SOURCE');
        $credis = new Credis_Client(getenv('TEST_REDIS_HOST'),6379);
        check($credis->get('private-redis-key') === 'private-redis-value', 'Credis GET changed');
        check($credis->rawCommand('GET',['private-redis-key']) === 'private-redis-value', 'Credis raw command changed');
        $credis = new Credis_Client(getenv('TEST_REDIS_HOST'),6379);
        $credis->forceStandalone();
        check($credis->get('private-redis-key') === 'private-redis-value', 'Standalone Credis GET changed');
        $redis->set('wrongtype','string');
        try { $redis->hGet('wrongtype','field'); } catch (RedisException $expected) {}
    }
} finally { $scope->detach(); $root->end(); $provider->forceFlush(); }
$spans=$memory->getSpans();
$sqlSpans=array_values(array_filter($spans,fn($s)=>$s->getAttributes()->has('db.query.normalized')));
check(count($sqlSpans)>=4,'SQL execute/fetch shapes missing');
$ids=[];
foreach($spans as $s){
    $ids[$s->getSpanId()]=true;
    check(!$s->getAttributes()->has('db.query.text') && !$s->getAttributes()->has('db.statement'),'Raw query exported');
    $encoded=json_encode($s->getAttributes()->toArray());
    check(!str_contains($encoded,'private-'),'Sensitive value exported');
    check($s->getTraceId()===$root->getContext()->getTraceId(),'Trace parentage lost');
}
foreach($spans as $s){if($s->getParentContext()->isValid())check(isset($ids[$s->getParentSpanId()]),'Missing parent span');}
$redisSpans=array_values(array_filter($spans,fn($s)=>$s->getAttributes()->get('db.system.name')==='redis'));
if(getenv('TEST_REDIS_HOST')) {
    $gets=array_filter($redisSpans,fn($s)=>$s->getName()==='Redis GET');
    check(count($gets)===4,'Redis/driver duplicates or missing Credis/native commands: '.count($gets));
    check(count($redisSpans)===7,'Unexpected Redis command count: '.count($redisSpans));
}
$globals->detach();$provider->shutdown();
echo 'PASS real PDO SQL shapes, redaction, results, exceptions and parentage', PHP_EOL;
if (getenv('TEST_REDIS_HOST')) { echo 'PASS Redis native/Credis commands and duplicate suppression', PHP_EOL; }
