<?php
declare(strict_types=1);

// Dependency-free contract checks, runnable on PHP 7.4. Magento itself is not booted.
namespace Magento\Framework\Component {
    class ComponentRegistrar
    {
        const MODULE = 'module';
        public static $modules = [];
        public static function register($type, $name, $path) { self::$modules[$name] = $path; }
    }
}
namespace Magento\Framework\View\Element {
    class Template
    {
        protected $_scopeConfig;
        public function __construct($config) { $this->_scopeConfig = $config; }
        public function getRequest() { return new class {
            public function getFullActionName() { return 'catalog_product_view'; }
        }; }
        public function getViewFileUrl($file) { return '/static/rum.js?x="quoted"'; }
        public function escapeUrl($text) { return htmlspecialchars($text, ENT_QUOTES, 'UTF-8'); }
        public function escapeHtmlAttr($text) { return htmlspecialchars($text, ENT_QUOTES, 'UTF-8'); }
    }
}
namespace {
    function check($condition, $message) {
        if (!$condition) { throw new \RuntimeException($message); }
    }
    spl_autoload_register(static function ($class) {
        throw new \RuntimeException('Base module tried loading an external class: ' . $class);
    });
    $module = (require __DIR__ . '/module-paths.php')['Observability'];
    require $module . '/registration.php';
    require $module . '/Block/Browser.php';
    check(isset(\Magento\Framework\Component\ComponentRegistrar::$modules['Perspective_Observability']), 'Missing registration');
    $config = new class {
        public $rate = '0.1';
        public function getValue($path, $scope) { return $this->rate; }
        public function isSetFlag($path, $scope) { return true; }
    };
    $block = new \Perspective\Observability\Block\Browser($config);
    check(json_decode($block->getBrowserConfig(), true) === ['page'=>'product', 'sampleRate'=>0.1, 'requireConsent'=>true], 'Default browser configuration');
    foreach (['-1'=>0, '2'=>1] as $rate=>$expected) {
        $config->rate = $rate;
        check(json_decode($block->getBrowserConfig(), true)['sampleRate'] == $expected, 'Unbounded sampling');
    }
    $config->rate = '0.1';
    $extension = new class($config) extends \Perspective\Observability\Block\Browser {
        public function getPageTypes(): array { return ['catalog_product_view'=>'content']; }
    };
    check(json_decode($extension->getBrowserConfig(), true)['page'] === 'content', 'Page extension ignored');
    ob_start();
    require $module . '/view/frontend/templates/browser.phtml';
    $html = ob_get_clean();
    check(strpos($html, '&quot;quoted&quot;') !== false, 'Unescaped legacy URL');
    check(strpos($html, '&quot;page&quot;') !== false, 'Unescaped legacy JSON');
    check(substr_count($html, '<script') === 1, 'Duplicate script');
    $secureRenderer = new class {
        public function renderTag($name, $attributes, $content, $escape) {
            check($name === 'script' && $attributes['defer'] === 'defer', 'Wrong renderer attributes');
            check(json_decode($attributes['data-observability-config'], true)['requireConsent'] === true, 'Consent missing');
            return 'secure-renderer-used';
        }
    };
    ob_start();
    require $module . '/view/frontend/templates/browser.phtml';
    check(trim(ob_get_clean()) === 'secure-renderer-used', 'Secure renderer bypassed');
    $badConfig = new class {
        public function getValue($path, $scope) { throw new \RuntimeException('Broken configuration'); }
    };
    $block = new \Perspective\Observability\Block\Browser($badConfig);
    check($block->getBrowserConfig() === '', 'Configuration failure must disable optional rendering');
    ob_start();
    require $module . '/view/frontend/templates/browser.phtml';
    check(ob_get_clean() === '', 'Broken configuration produced partial HTML');
    $block = new class($config) extends \Perspective\Observability\Block\Browser {
        public function getPageTypes(): array { return ['catalog_product_view'=>"\xB1\x31"]; }
    };
    check($block->getBrowserConfig() === '', 'Invalid UTF-8 escaped the optional module');
    $block = new class($config) extends \Perspective\Observability\Block\Browser {
        public function getViewFileUrl($file) { throw new \RuntimeException('Missing static asset'); }
    };
    ob_start();
    require $module . '/view/frontend/templates/browser.phtml';
    check(ob_get_clean() === '', 'Asset failure produced partial HTML');
    $block = new \Perspective\Observability\Block\Browser($config);
    $secureRenderer = new class {
        public function renderTag($name, $attributes, $content, $escape) { throw new \RuntimeException('CSP renderer failure'); }
    };
    ob_start();
    require $module . '/view/frontend/templates/browser.phtml';
    check(ob_get_clean() === '', 'CSP rendering failure leaked into the storefront');
    $defaults = simplexml_load_file($module . '/etc/config.xml');
    check((string) $defaults->default->observability->browser->enabled === '0', 'RUM must default off');
    check(!is_dir($module . '/tools'), 'Installation tools must not ship in the module');
    if (is_file($module . '/Runtime.php')) {
        $cron = simplexml_load_file($module . '/etc/crontab.xml');
        check(count($cron->group) === 1 && count($cron->group->job) === 1, 'Unexpected base cron jobs');
        check((string) $cron->group->job['name'] === 'perspective_observability_heartbeat', 'Heartbeat job changed identity');
        check((string) $cron->group->job['instance'] === 'Perspective\\Observability\\Cron\\Heartbeat', 'Heartbeat requires a tracing adapter');
    }
    echo 'PASS base module on PHP ' . PHP_VERSION . ': SDK-free registration, configuration, extension, escaping and rendering failure isolation', PHP_EOL;
}
