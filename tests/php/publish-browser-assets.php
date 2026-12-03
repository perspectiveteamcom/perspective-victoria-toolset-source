<?php
declare(strict_types=1);
// Targeted development publish; production should use its normal static-content build.
require '/var/www/html/app/bootstrap.php';
$theme = $argv[1] ?? '';
$locale = $argv[2] ?? '';
if (!preg_match('~^[A-Za-z0-9_-]+/[A-Za-z0-9_-]+$~', $theme) || !preg_match('/^[a-z]{2}_[A-Z]{2}$/', $locale)) {
    throw new InvalidArgumentException('Expected Vendor/theme and language_COUNTRY');
}
$om = \Magento\Framework\App\Bootstrap::create(BP, $_SERVER)->getObjectManager();
$om->get(\Magento\Framework\App\State::class)->setAreaCode('frontend');
$asset = $om->get(\Magento\Framework\View\Asset\Repository::class)->createAsset(
    'Perspective_Observability::js/rum.js', ['area' => 'frontend', 'theme' => $theme, 'locale' => $locale, 'publish' => true]
);
$target = BP . '/pub/static/' . $asset->getPath();
$source = $asset->getSourceFile();
if (is_file($target) && hash_file('sha256', $target) !== hash_file('sha256', $source)) {
    throw new RuntimeException('Existing asset differs; use the normal static-content deployment procedure');
}
$published = $om->get(\Magento\Framework\App\View\Asset\Publisher::class)->publish($asset);
echo json_encode(['asset' => $asset->getPath(), 'published' => $published, 'sha256' => hash_file('sha256', $target)]), PHP_EOL;
