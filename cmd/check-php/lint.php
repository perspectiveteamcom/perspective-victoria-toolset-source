<?php
$count = 0;
foreach (array_slice($argv, 1) as $directory) {
    foreach (new RecursiveIteratorIterator(new RecursiveDirectoryIterator($directory)) as $file) {
        if (!$file->isFile() || !in_array($file->getExtension(), ['php', 'phtml'], true)) { continue; }
        exec(escapeshellarg(PHP_BINARY) . ' -n -l ' . escapeshellarg($file->getPathname()) . ' 2>&1', $output, $status);
        if ($status) { fwrite(STDERR, implode("\n", $output)); exit($status); }
        $output = []; $count++;
    }
}
echo json_encode(['php' => PHP_VERSION, 'files' => $count]), "\n";
