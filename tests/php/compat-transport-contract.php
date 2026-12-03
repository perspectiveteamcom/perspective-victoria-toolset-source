<?php
declare(strict_types=1);
namespace Perspective\ObservabilityCompat\Model {
    function microtime($float) { return $GLOBALS['clock']; }
    function curl_init($endpoint) {
        $GLOBALS['attempts']++;
        return $GLOBALS['fault'] === 'init' ? false : new \stdClass();
    }
    function curl_setopt_array($curl, $options) { $GLOBALS['options'] = $options; return $GLOBALS['fault'] !== 'options'; }
    function curl_exec($curl) { if ($GLOBALS['fault'] === 'throw') { throw new \RuntimeException('transport'); } return $GLOBALS['fault'] !== 'send'; }
    function curl_getinfo($curl, $option) { return $GLOBALS['fault'] === 'status' ? 503 : 202; }
    function curl_close($curl) { $GLOBALS['closed']++; }
}
namespace {
    foreach (['CURLOPT_POST','CURLOPT_POSTFIELDS','CURLOPT_HTTPHEADER','CURLOPT_CONNECTTIMEOUT_MS','CURLOPT_TIMEOUT_MS',
              'CURLOPT_NOSIGNAL','CURLOPT_FOLLOWLOCATION','CURLOPT_WRITEFUNCTION','CURLINFO_RESPONSE_CODE'] as $index=>$name) {
        if (!defined($name)) { define($name, $index+1); }
    }
    require (require __DIR__ . '/module-paths.php')['ObservabilityCompat'] . '/Model/HttpSender.php';
    function check($ok,$message) { if (!$ok) { throw new \RuntimeException($message); } }
    foreach (['init','options','send','status','throw'] as $fault) {
        $GLOBALS['clock']=100.0; $GLOBALS['attempts']=0; $GLOBALS['closed']=0; $GLOBALS['fault']=$fault;
        $sender=new \Perspective\ObservabilityCompat\Model\HttpSender();
        ob_start();
        check(!$sender->post('http://127.0.0.1:9411/api/v2/spans','[]'),'Failure accepted');
        check(!$sender->post('http://127.0.0.1:4318/v1/metrics','{}'),'Shared backoff ignored');
        check($GLOBALS['attempts']===1,'Retried during backoff');
        $GLOBALS['clock']=106.0; $GLOBALS['fault']='';
        check($sender->post('http://127.0.0.1:4318/v1/metrics','{}'),'Did not recover');
        check($GLOBALS['attempts']===2,'Recovery attempt missing');
        check(ob_get_clean()==='','Transport emitted response output');
        check($GLOBALS['options'][CURLOPT_CONNECTTIMEOUT_MS]===50 && $GLOBALS['options'][CURLOPT_TIMEOUT_MS]===250,'Timeouts unbounded');
        check($GLOBALS['options'][CURLOPT_FOLLOWLOCATION]===false,'Redirects enabled');
        check(($GLOBALS['options'][CURLOPT_WRITEFUNCTION])(null,str_repeat('x',1000000))===1000000,'Response discard callback invalid');
        check(!$sender->post('http://user:pass@example.com/','{}'),'Endpoint credentials accepted');
        check(!$sender->post('file:///tmp/telemetry','{}'),'Non-HTTP endpoint accepted');
        check(!$sender->post('http://127.0.0.1/',str_repeat('x',524289)),'Oversized payload accepted');
        check($GLOBALS['attempts']===2,'Rejected payload reached cURL');
    }
    echo "PASS compat transport: timeouts, no redirects/output, size bound, init/options/send/status exceptions, shared backoff and recovery\n";
}
