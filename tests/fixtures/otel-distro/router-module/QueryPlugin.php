<?php
namespace Fixture\RouterProbe;

/** Test fixture: issues a nested query without adding tracing instrumentation. */
class QueryPlugin
{
    public function aroundQuery($subject, callable $proceed, $sql, $bind = [])
    {
        if ($sql === 'SELECT 900002') {
            $subject->query('SELECT 900003');
        }
        if (($sql === 'SELECT 900005' || $sql === 'SELECT 900006') && \Fiber::getCurrent()) {
            \Fiber::suspend();
        }
        return $proceed($sql, $bind);
    }
}
