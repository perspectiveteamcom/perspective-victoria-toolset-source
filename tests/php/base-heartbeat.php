<?php
declare(strict_types=1);

namespace Magento\Cron\Model {
    class Schedule {
        public $messages;
        public function setMessages($value) { $this->messages=$value; }
    }
}
namespace Magento\Framework\App {
    class ResourceConnection {
        public $db;
        public function __construct($db) { $this->db=$db; }
        public function getConnection() { return $this->db; }
        public function getTableName($name) { return 'fixture_'.$name; }
    }
}
namespace Perspective\Observability\Model {
    class CronRetention {
        public $sufficient=true;
        public $fingerprint='policy-a';
        public $fail=false;
        public function plan(): array {
            if ($this->fail) { throw new \RuntimeException('Controlled policy failure'); }
            return ['sufficient'=>$this->sufficient,'fingerprint'=>$this->fingerprint];
        }
    }
}
namespace {
    function check($condition,$message) { if (!$condition) { throw new \RuntimeException($message); } }
    $module=(require __DIR__.'/module-paths.php')['Observability'];
    require $module.'/Cron/Heartbeat.php';
    $db=new class {
        public $now=1800000000;
        public $row=false;
        public function fetchOne($query) { return $this->now; }
        public function quoteIdentifier($value) { return '`'.$value.'`'; }
        public function fetchRow($query) { return $this->row; }
    };
    $policy=new \Perspective\Observability\Model\CronRetention();
    $job=new \Perspective\Observability\Cron\Heartbeat($policy,new \Magento\Framework\App\ResourceConnection($db));
    $run=static function () use ($job) {
        $schedule=new \Magento\Cron\Model\Schedule();
        $job->execute($schedule);
        return json_decode($schedule->messages,true);
    };
    $first=$run();
    check($first['sufficient'] && $first['since']===$db->now,'First check claimed historic coverage');
    $previous=$first;$previous['since']=$db->now-90000;
    $db->row=['messages'=>json_encode($previous),'finished'=>$db->now-60];
    check($run()['since']===$previous['since'],'Continuous policy lost its start');
    $policy->fingerprint='policy-b';
    check($run()['since']===$db->now,'Changed policy retained an old coverage start');
    $policy->fingerprint='policy-a';$db->row['finished']=$db->now-181;
    check($run()['since']===$db->now,'Missing heartbeat did not restart coverage');
    foreach (['not-json','[]','null','{"sufficient":true,"since":1}',
        json_encode(array_merge($previous,['since'=>$db->now+1])),
        json_encode(array_merge($previous,['since'=>(string)$previous['since']])),
        json_encode(array_merge($previous,['sufficient'=>'true']))] as $message) {
        $db->row=['messages'=>$message,'finished'=>$db->now-60];
        check($run()['since']===$db->now,'Invalid marker qualified history');
    }
    $policy->sufficient=false;
    check(!$run()['sufficient'] && $run()['since']===0,'Insufficient policy qualified history');
    $policy->sufficient=true;$policy->fail=true;
    check($run()===['version'=>1,'sufficient'=>false,'since'=>0,'fingerprint'=>''],'Policy exception escaped or qualified history');
    check(!class_exists('OpenTelemetry\\API\\Globals',false),'Heartbeat loaded a tracing SDK');
    echo "PASS heartbeat: continuity, gaps, changed/invalid policy, failure isolation, no SDK\n";
}
