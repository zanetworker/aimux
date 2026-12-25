import { test } from 'node:test';
import assert from 'node:assert/strict';
import { gatewayBadge } from './gateway.ts';

// No OpenShell in config: the server says unconfigured, the header shows no badge.
test('unconfigured gateway hides the badge', () => {
  assert.equal(gatewayBadge({
    status: 'unconfigured',
    available: false,
    message: 'remote backend not configured — set remote.backend: openshell in ~/.aimux/config.yaml',
  }), null);
});

test('an absent health answer hides the badge', () => {
  assert.equal(gatewayBadge(null), null);
  assert.equal(gatewayBadge(undefined), null);
});

// A configured gateway that answered: teal Gateway badge.
test('connected gateway', () => {
  assert.deepEqual(gatewayBadge({ status: 'connected', available: true }), {
    available: true,
    label: 'Gateway',
    title: 'OpenShell gateway connected',
  });
});

// A configured gateway that did not answer: red Gateway down badge with the server's message.
test('configured but unreachable gateway is down', () => {
  const msg = 'gateway not running at http://127.0.0.1:8090 — start with: openshell-gateway';
  assert.deepEqual(gatewayBadge({ status: 'error', available: false, message: msg }), {
    available: false,
    label: 'Gateway down',
    title: msg,
  });
});

// The health request itself failed: keep the existing down badge.
test('health check failure is down', () => {
  assert.deepEqual(gatewayBadge({ status: 'error', available: false, message: 'health check failed' }), {
    available: false,
    label: 'Gateway down',
    title: 'health check failed',
  });
});
