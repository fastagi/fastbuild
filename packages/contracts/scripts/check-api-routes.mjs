import { execFile } from 'node:child_process';
import { readFile } from 'node:fs/promises';
import { promisify } from 'node:util';
import { fileURLToPath } from 'node:url';

import { parse } from 'yaml';

const execute = promisify(execFile);
const apiDirectory = fileURLToPath(new URL('../../../api/', import.meta.url));
const schemaPath = fileURLToPath(new URL('../openapi.yaml', import.meta.url));
const httpMethods = new Set(['delete', 'get', 'head', 'options', 'patch', 'post', 'put', 'trace']);

// Runtime routes that are not JSON API operations and stay outside the contract.
const undocumentedRoutes = new Map([
  ['GET /', 'service banner'],
  ['GET /metrics', 'Prometheus text exposition, not a JSON operation'],
]);

// Operation extension naming the exact permission key the Go route declares and enforces.
const requiredPermissionExtension = 'x-required-permission';
const permissionKeyPattern = /^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)+$/;

const schema = parse(await readFile(schemaPath, 'utf8'));
const declaredRoutes = [];
const declaredPermissions = new Map();
const malformedPermissions = [];
for (const [path, pathItem] of Object.entries(schema.paths ?? {})) {
  for (const [method, operation] of Object.entries(pathItem ?? {})) {
    if (!httpMethods.has(method)) continue;
    const route = routeKey(method, path);
    declaredRoutes.push(route);
    if (operation === null || typeof operation !== 'object') continue;
    if (!Object.hasOwn(operation, requiredPermissionExtension)) continue;
    const permission = operation[requiredPermissionExtension];
    if (typeof permission !== 'string' || permission.length > 100 || !permissionKeyPattern.test(permission)) {
      malformedPermissions.push(`${route} (${JSON.stringify(permission)})`);
      continue;
    }
    declaredPermissions.set(route, permission);
  }
}
if (malformedPermissions.length > 0) {
  throw new Error(
    `OpenAPI ${requiredPermissionExtension} must be one canonical permission key: ${malformedPermissions.join(', ')}`,
  );
}
if (declaredRoutes.length === 0) throw new Error('OpenAPI contract has no HTTP operations');
const duplicates = declaredRoutes.filter((route, index) => declaredRoutes.indexOf(route) !== index);
if (duplicates.length > 0) {
  throw new Error(`OpenAPI declares the same normalized operation twice: ${duplicates.join(', ')}`);
}

// Assemble the catalog with every optional starter selected so each starter's routes are checked.
// Values below only satisfy configuration validation; nothing is served or stored.
const baseEnvironment = {
  ...process.env,
  APP_ENV: 'development',
  AI_ENABLED: 'false',
  DB_ENABLED: 'false',
  // Local api/.env files must not change which starters validate.
  FASTBUILD_IGNORE_ENV_FILES: 'true',
};
const starterCatalog = await fastbuild(['starter:list', '--format=json'], {
  ...baseEnvironment,
  OPTIONAL_STARTERS: '',
});
const optionalStarters = starterCatalog.starters
  .filter(starter => starter.mode === 'optional')
  .map(starter => starter.name);
const runtimeCatalog = await fastbuild(['route:list', '--format=json'], {
  ...baseEnvironment,
  OPTIONAL_STARTERS: optionalStarters.join(','),
  OPERATOR_ALLOWED_ORIGINS: 'http://127.0.0.1:4173',
  WEBHOOK_ENCRYPTION_KEY: 'route-catalog-only-webhook-key-0123456789abcdef',
  ASSET_TRANSFER_SIGNING_KEY: 'route-catalog-only-asset-signing-key-0123456789',
});

const runtimeRoutes = new Set(runtimeCatalog.routes.map(route => routeKey(route.method, route.path)));
const declared = new Set(declaredRoutes);

const missingFromRuntime = declaredRoutes.filter(route => !runtimeRoutes.has(route));
const missingFromContract = [...runtimeRoutes].filter(
  route => !declared.has(route) && !undocumentedRoutes.has(route),
);
const failures = [];
if (missingFromRuntime.length > 0) {
  failures.push(`OpenAPI operations missing from the Go route assembly: ${missingFromRuntime.join(', ')}`);
}
if (missingFromContract.length > 0) {
  failures.push(`Go routes missing from openapi.yaml: ${missingFromContract.sort().join(', ')}`);
}

// The declared permission is compared in both directions: a route guarded by a key the contract
// omits and a contract key no route enforces are both drift.
const runtimePermissions = new Map(
  runtimeCatalog.routes
    .filter(route => route.required_permission !== undefined)
    .map(route => [routeKey(route.method, route.path), route.required_permission]),
);
const permissionDrift = [];
for (const route of new Set([...declaredPermissions.keys(), ...runtimePermissions.keys()])) {
  if (!declared.has(route) || !runtimeRoutes.has(route)) continue; // reported above
  const contractPermission = declaredPermissions.get(route);
  const runtimePermission = runtimePermissions.get(route);
  if (contractPermission !== runtimePermission) {
    permissionDrift.push(
      `${route}: openapi.yaml declares ${contractPermission ?? 'none'}, the Go route declares ${runtimePermission ?? 'none'}`,
    );
  }
}
if (permissionDrift.length > 0) {
  failures.push(`${requiredPermissionExtension} does not match the Go route catalog:\n  ${permissionDrift.sort().join('\n  ')}`);
}
if (failures.length > 0) throw new Error(failures.join('\n'));

console.log(
  `OpenAPI route check passed (${declaredRoutes.length} operations, ${runtimeRoutes.size} runtime routes ` +
    `with ${optionalStarters.length} optional starters, ${undocumentedRoutes.size} intentionally undocumented, ` +
    `${runtimePermissions.size} required permissions matched).`,
);

async function fastbuild(args, env) {
  const { stdout } = await execute('go', ['run', './cmd/fastbuild', ...args], {
    cwd: apiDirectory,
    env,
    maxBuffer: 4 * 1024 * 1024,
  });
  return JSON.parse(stdout);
}

function routeKey(method, path) {
  const normalizedPath = path.replace(/\{[^/{}]+\}/g, '{}').replace(/:[^/]+/g, '{}');
  return `${method.toUpperCase()} ${normalizedPath}`;
}
