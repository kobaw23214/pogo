import test from 'node:test';
import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import { existsSync } from 'node:fs';
import { chmod, mkdir, mkdtemp, readdir, readFile, rm, symlink, writeFile } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { installCompanyTrust, pemCertificates, prepareCompanyTrust, readCompanyCertificates } from '../src/company-ca.js';
import { WaylandRuntime, WaylandSessionHost } from '../src/wayland.js';

// Public certificates only: an authority, and a self-signed server
// certificate that is not one (CA:FALSE). Valid until 2126.
const AUTHORITY = `-----BEGIN CERTIFICATE-----
MIIBpjCCAUugAwIBAgIUHck3rVo52iPIek2ki4UIOpXKVRcwCgYIKoZIzj0EAwIw
HzEdMBsGA1UEAwwUUG9nbyBUZXN0IENvbXBhbnkgQ0EwIBcNMjYxMTI3MTEyNjMx
WhgPMjEyNjExMDMxMTI2MzFaMB8xHTAbBgNVBAMMFFBvZ28gVGVzdCBDb21wYW55
IENBMFkwEwYHKoZIzj0CAQYIKoZIzj0DAQcDQgAEtAV0WhgvaBAuRrvBlk79yelC
QpvBRkdiYBMz01ZB5PchR6FEoGKtxy3APtwnpOum1um/qq3dQFw7tiS5hMVLY6Nj
MGEwHQYDVR0OBBYEFBpIUoAIHTDr2RUeQFzyvrC13okMMB8GA1UdIwQYMBaAFBpI
UoAIHTDr2RUeQFzyvrC13okMMA8GA1UdEwEB/wQFMAMBAf8wDgYDVR0PAQH/BAQD
AgEGMAoGCCqGSM49BAMCA0kAMEYCIQCzela7NjYIsey91WCAclo9mx4mtyf7FaeK
pjSoe0ERUgIhAP5KnOSODfHgwNmNA8w/bjWnihwLUm5shxHmmx2anDFq
-----END CERTIFICATE-----
`;
const SELF_SIGNED = `-----BEGIN CERTIFICATE-----
MIIBpjCCAU2gAwIBAgIUAcuYkXNSmIdIsGzvWUwWTx72zw4wCgYIKoZIzj0EAwIw
GzEZMBcGA1UEAwwQaW50cmFuZXQuZXhhbXBsZTAgFw0yNjExMjcxMTI2MzFaGA8y
MTI2MTEwMzExMjYzMVowGzEZMBcGA1UEAwwQaW50cmFuZXQuZXhhbXBsZTBZMBMG
ByqGSM49AgEGCCqGSM49AwEHA0IABEguT/szrumwD42b5FlL1OsrQRpLuLs+96wz
Ig8zwYrqmHtZbx2+ush5lTYdh7S11SrGHsWyLkIEEaUg9nRoC8+jbTBrMB0GA1Ud
DgQWBBS9799Ylo+9cCwanbNGyy4Te+tPnzAfBgNVHSMEGDAWgBS9799Ylo+9cCwa
nbNGyy4Te+tPnzAbBgNVHREEFDASghBpbnRyYW5ldC5leGFtcGxlMAwGA1UdEwEB
/wQCMAAwCgYIKoZIzj0EAwIDRwAwRAIgLWMXy8lNikXUKntBpNmAfqLGXw6CFnHv
xpx0esOyqgACIFdWdD8WphUf/6mQaTV8kFYoDtIwtxfgaiQfcmlR1hgp
-----END CERTIFICATE-----
`;
// Spelled in two halves so no scanner mistakes the fixture for a real key.
const NOT_A_KEY = '-----BEGIN ' + 'PRIVATE KEY-----\nAAAA\n-----END ' + 'PRIVATE KEY-----\n';
const der = pem => pemCertificates(pem)[0];

async function scratch(t) {
  const dir = await mkdtemp(join(tmpdir(), 'pogo-company-ca-'));
  t.after(() => rm(dir, { recursive: true, force: true }));
  return dir;
}

// Stands in for certutil: records each call and what it was given, and
// writes the database files the way certutil -N does.
function fakeCertutil({ fail = () => false } = {}) {
  const calls = [], imported = [];
  const run = async (file, args) => {
    calls.push([file, ...args]);
    const error = fail(args);
    if (error) throw error;
    const database = args[args.indexOf('-d') + 1].replace(/^sql:/, '');
    if (args[0] === '-N') for (const name of ['cert9.db', 'key4.db', 'pkcs11.txt']) await writeFile(join(database, name), name);
    if (args[0] === '-A') imported.push(await readFile(args[args.indexOf('-i') + 1]));
  };
  return { calls, imported, run };
}

test('certificates are taken from PEM blocks only, whatever else a file holds', () => {
  const mixed = 'notes before\r\n' + AUTHORITY.replace(/\n/g, '\r\n') + NOT_A_KEY + SELF_SIGNED + 'trailing text';
  assert.deepEqual(pemCertificates(mixed), [der(AUTHORITY), der(SELF_SIGNED)]);
  assert.deepEqual(pemCertificates(NOT_A_KEY + 'README: put the company CA here'), []);
});

test('the directory is read like SSL_CERT_DIR: every regular file, its certificates, each once', async t => {
  const dir = await scratch(t);
  assert.deepEqual(await readCompanyCertificates(join(dir, 'missing')), { certificates: [], skipped: [] });
  await writeFile(join(dir, 'b-company.pem'), AUTHORITY);
  await writeFile(join(dir, 'a-server.crt'), SELF_SIGNED + NOT_A_KEY);
  await writeFile(join(dir, 'c-again.pem'), AUTHORITY);
  await writeFile(join(dir, 'README.txt'), 'Put the company CA certificates (PEM) here, then bash deploy.sh restart.\n');
  await writeFile(join(dir, 'stray.key'), NOT_A_KEY);
  await writeFile(join(dir, 'broken.pem'), '-----BEGIN CERTIFICATE-----\nAAAA\n-----END CERTIFICATE-----\n');
  await writeFile(join(dir, 'huge.pem'), AUTHORITY + 'x'.repeat(1024 * 1024));
  await mkdir(join(dir, 'nested.pem'));
  await symlink(join(dir, 'b-company.pem'), join(dir, 'link.pem'));
  const { certificates, skipped } = await readCompanyCertificates(dir);
  assert.deepEqual(certificates.map(({ file, authority }) => [file, authority]), [['a-server.crt', false], ['b-company.pem', true]]);
  assert.deepEqual(certificates.map(c => c.der), [der(SELF_SIGNED), der(AUTHORITY)]);
  assert.deepEqual(skipped, [{ file: 'broken.pem', reason: 'not a valid certificate' }, { file: 'huge.pem', reason: 'larger than 1 MiB' }]);
});

test('a file the browser cannot read is named, not fatal', { skip: process.getuid?.() === 0 && 'root reads every file' }, async t => {
  const dir = await scratch(t);
  await writeFile(join(dir, 'company.pem'), AUTHORITY);
  await writeFile(join(dir, 'private.pem'), SELF_SIGNED); await chmod(join(dir, 'private.pem'), 0);
  const { certificates, skipped } = await readCompanyCertificates(dir);
  assert.deepEqual(certificates.map(c => c.file), ['company.pem']);
  assert.deepEqual(skipped, [{ file: 'private.pem', reason: 'not readable by the browser' }]);
});

test('one database is written: authorities trusted to issue, a self-signed server certificate as itself', async t => {
  const dir = await scratch(t), work = await scratch(t);
  await writeFile(join(dir, 'company.pem'), AUTHORITY);
  await writeFile(join(dir, 'server.crt'), SELF_SIGNED);
  const certutil = fakeCertutil();
  const trust = await prepareCompanyTrust({ dir, work, certutil: '/opt/nss/certutil', run: certutil.run });
  const database = join(work, 'nssdb');
  assert.deepEqual(trust, { database, trusted: 2, skipped: [] });
  assert.deepEqual(certutil.calls, [
    ['/opt/nss/certutil', '-N', '-d', `sql:${database}`, '--empty-password'],
    ['/opt/nss/certutil', '-A', '-d', `sql:${database}`, '-n', 'pogo-company-1', '-t', 'C,,', '-i', join(work, 'company-1.der')],
    ['/opt/nss/certutil', '-A', '-d', `sql:${database}`, '-n', 'pogo-company-2', '-t', 'P,,', '-i', join(work, 'company-2.der')],
  ]);
  assert.deepEqual(certutil.imported, [der(AUTHORITY), der(SELF_SIGNED)]);
  // Only the database stays behind; the certificate files handed to certutil are gone.
  assert.deepEqual((await readdir(work)).sort(), ['nssdb']);
});

test('nothing to trust, no certutil, or nothing it accepts: no database, and the browser starts anyway', async t => {
  const empty = await scratch(t), work = await scratch(t);
  await writeFile(join(empty, 'README.txt'), 'no certificate here\n');
  const unused = fakeCertutil();
  assert.deepEqual(await prepareCompanyTrust({ dir: empty, work, run: unused.run }), { database: null, trusted: 0, skipped: [] });
  assert.deepEqual(await prepareCompanyTrust({ dir: join(empty, 'missing'), work, run: unused.run }), { database: null, trusted: 0, skipped: [] });
  assert.deepEqual(unused.calls, []);

  const dir = await scratch(t);
  await writeFile(join(dir, 'company.pem'), AUTHORITY);
  await writeFile(join(dir, 'server.crt'), SELF_SIGNED);
  const missing = Object.assign(new Error('spawn certutil ENOENT'), { code: 'ENOENT' });
  assert.deepEqual(await prepareCompanyTrust({ dir, work, run: fakeCertutil({ fail: () => missing }).run }),
    { database: null, trusted: 0, skipped: [], warning: 'certutil is missing from this image' });
  assert.deepEqual(await readdir(work), []);

  const refusesTheServer = fakeCertutil({ fail: args => args.includes('P,,') && new Error('SEC_ERROR_BAD_DER') });
  const partly = await prepareCompanyTrust({ dir, work, run: refusesTheServer.run });
  assert.equal(partly.trusted, 1);
  assert.deepEqual(partly.skipped, [{ file: 'server.crt', reason: 'certutil refused it' }]);

  const refusesAll = fakeCertutil({ fail: args => args[0] === '-A' && new Error('SEC_ERROR_BAD_DER') });
  const none = await prepareCompanyTrust({ dir, work: await scratch(t), run: refusesAll.run });
  assert.deepEqual([none.database, none.trusted, none.skipped.length], [null, 0, 2]);
});

test('each session gets its own copy where Chromium looks for it', async t => {
  const dir = await scratch(t), work = await scratch(t), home = await scratch(t);
  await writeFile(join(dir, 'company.pem'), AUTHORITY);
  const { database } = await prepareCompanyTrust({ dir, work, run: fakeCertutil().run });
  assert.equal(await installCompanyTrust(null, home), false);
  assert.equal(existsSync(join(home, '.pki')), false);
  assert.equal(await installCompanyTrust(database, home), true);
  assert.deepEqual((await readdir(join(home, '.pki', 'nssdb'))).sort(), ['cert9.db', 'key4.db']);
  assert.equal(await readFile(join(home, '.pki', 'nssdb', 'cert9.db'), 'utf8'), 'cert9.db');
});

test('the runtime writes the database once at start, under its own directory', async t => {
  const dir = await scratch(t);
  await writeFile(join(dir, 'company.pem'), AUTHORITY);
  const certutil = fakeCertutil();
  const runtime = new WaylandRuntime({ deviceScaleFactor: 2, udpPortRange: '20000-20001', network: 'lan', playoutDelay: 'zero' },
    { stream: '/usr/bin/false', companyCA: { dir, run: certutil.run } });
  await assert.rejects(runtime.start(), /media service failed to start/);
  assert.equal(runtime.companyTrust.trusted, 1);
  assert.equal(runtime.companyTrust.database, join(runtime.dir, 'company-ca', 'nssdb'));
  assert.equal(certutil.calls.filter(call => call[1] === '-N').length, 1);
});

test('a session has the database in its HOME before anything of it starts', async t => {
  const dir = await scratch(t), runtimeDir = await scratch(t), work = await scratch(t);
  await writeFile(join(dir, 'company.pem'), AUTHORITY);
  const companyTrust = await prepareCompanyTrust({ dir, work, run: fakeCertutil().run });
  let seen;
  const runtime = { dir: runtimeDir, sandbox: true, companyTrust, rpc: { request: async () => { seen = await readdir(join(runtimeDir, (await readdir(runtimeDir))[0], '.pki', 'nssdb')); throw new Error('compositor not started in this test'); } } };
  await assert.rejects(new WaylandSessionHost(runtime, 'company-ca-session').start(), /compositor not started/);
  assert.deepEqual(seen.sort(), ['cert9.db', 'key4.db']);
});

const certutilPresent = spawnSync('certutil', ['-H'], { stdio: 'ignore' }).error?.code !== 'ENOENT';
test('the real certutil records an authority as C and a self-signed server certificate as P', { skip: !certutilPresent && 'certutil is not installed here (it is in the browser image)' }, async t => {
  const dir = await scratch(t), work = await scratch(t);
  await writeFile(join(dir, 'company.pem'), AUTHORITY);
  await writeFile(join(dir, 'server.crt'), SELF_SIGNED);
  const trust = await prepareCompanyTrust({ dir, work });
  assert.deepEqual([trust.trusted, trust.skipped], [2, []]);
  const listing = spawnSync('certutil', ['-L', '-d', `sql:${trust.database}`], { encoding: 'utf8' }).stdout;
  assert.match(listing, /pogo-company-1\s+C,,/);
  assert.match(listing, /pogo-company-2\s+P,,/);
});
