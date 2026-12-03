<?php
declare(strict_types=1);

// Fresh, isolated database only. No tracing APIs or instrumentation hooks.
require '/app/app/bootstrap.php';
$bootstrap = \Magento\Framework\App\Bootstrap::create(BP, $_SERVER);
$objects = $bootstrap->getObjectManager();
$objects->get(\Magento\Framework\App\State::class)->setAreaCode('adminhtml');
$stores = $objects->get(\Magento\Store\Model\StoreManagerInterface::class);
$store = $stores->getStore('default');
$category = $objects->create(\Magento\Catalog\Model\Category::class);
$category->setName('Trace acceptance category')->setIsActive(true)->setIncludeInMenu(true)
    ->setParentId(2)->setPath('1/2')->setUrlKey('trace-category')->setStoreId(0);
$category = $objects->get(\Magento\Catalog\Api\CategoryRepositoryInterface::class)->save($category);
$product = $objects->create(\Magento\Catalog\Model\Product::class);
$product->setSku('trace-acceptance-product')->setName('Trace acceptance product')
    ->setTypeId('simple')->setAttributeSetId($product->getDefaultAttributeSetId())
    ->setStatus(1)->setVisibility(4)->setPrice(42)->setWeight(1)
    ->setWebsiteIds([(int)$store->getWebsiteId()])->setCategoryIds([(int)$category->getId()])
    ->setUrlKey('trace-product')->setTaxClassId(0)
    ->setStockData(['use_config_manage_stock' => 1, 'qty' => 100, 'is_in_stock' => 1]);
$product = $objects->get(\Magento\Catalog\Api\ProductRepositoryInterface::class)->save($product);
if (!$product->getId() || !$category->getId()) {
    throw new \RuntimeException('Fixture product/category was not persisted');
}
echo json_encode(['product_id' => (int)$product->getId(), 'category_id' => (int)$category->getId()]), "\n";
