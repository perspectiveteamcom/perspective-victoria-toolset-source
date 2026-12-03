<?php
declare(strict_types=1);
require '/var/www/html/app/bootstrap.php';
$bootstrap = \Magento\Framework\App\Bootstrap::create(BP, $_SERVER);
$om = $bootstrap->getObjectManager();
$resource = $om->get(\Magento\Framework\App\ResourceConnection::class);
$table = $resource->getConnection()->quoteIdentifier($resource->getTableName('cron_schedule'));
$rows = $resource->getConnection()->fetchAll("SELECT job_code,status,scheduled_at,executed_at,finished_at FROM {$table} WHERE job_code='perspective_observability_heartbeat' ORDER BY schedule_id DESC LIMIT 8");
echo json_encode($rows, JSON_PRETTY_PRINT), PHP_EOL;
