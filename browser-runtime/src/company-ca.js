import { execFile } from 'node:child_process';
import { X509Certificate } from 'node:crypto';
import { copyFile, mkdir, readdir, readFile, rm, stat, writeFile } from 'node:fs/promises';
import { join } from 'node:path';

// A company's own certificate authority, so the native Chromium opens intranet
// sites the way the main service reaches the company's model.
//
// The installer puts public certificates (PEM) into the bundle's init/ca/,
// which Compose mounts read-only at /etc/pogo-ca in both containers. The main
// service reads it through SSL_CERT_DIR; Chromium on Linux does not. Locally
// added trust lives in the NSS database under $HOME/.pki/nssdb, and every
// native session runs Chromium with a HOME of its own. So the worker writes one
// database when it starts and copies it into each session's HOME before that
// session's Chromium starts: a session never sees what another one changed.
export const DEFAULT_COMPANY_CA_DIR = '/etc/pogo-ca';
const DATABASE_FILES = ['cert9.db', 'key4.db'];
const MAX_FILE_BYTES = 1024 * 1024;
const MAX_CERTIFICATES = 64;
const PEM_CERTIFICATE = /-----BEGIN CERTIFICATE-----([A-Za-z0-9+/=\s]*?)-----END CERTIFICATE-----/g;

export function pemCertificates(text) {
  return [...text.matchAll(PEM_CERTIFICATE)].map(match => Buffer.from(match[1].replace(/\s+/g, ''), 'base64'));
}

// Every certificate in dir, in file-name order, read the way Go reads
// SSL_CERT_DIR: any regular file, its PEM certificate blocks, nothing else.
// A private key next to them is never read into anything.
export async function readCompanyCertificates(dir) {
  let names;
  try { names = (await readdir(dir)).sort(); }
  catch (error) { if (error.code === 'ENOENT') return { certificates: [], skipped: [] }; throw error; }
  const certificates = [], skipped = [], seen = new Set();
  for (const file of names) {
    const path = join(dir, file);
    let text;
    try {
      const info = await stat(path);
      if (!info.isFile()) continue;
      if (info.size > MAX_FILE_BYTES) { skipped.push({ file, reason: 'larger than 1 MiB' }); continue; }
      text = await readFile(path, 'latin1');
    } catch { skipped.push({ file, reason: 'not readable by the browser' }); continue; }
    for (const der of pemCertificates(text)) {
      let certificate;
      try { certificate = new X509Certificate(der); } catch { skipped.push({ file, reason: 'not a valid certificate' }); continue; }
      if (seen.has(certificate.fingerprint256)) continue;
      seen.add(certificate.fingerprint256);
      if (certificates.length >= MAX_CERTIFICATES) { skipped.push({ file, reason: `more than ${MAX_CERTIFICATES} certificates` }); continue; }
      certificates.push({ file, der, authority: certificate.ca });
    }
  }
  return { certificates, skipped };
}

const execute = (file, args) => new Promise((resolve, reject) => {
  execFile(file, args, { timeout: 15_000 }, error => error ? reject(error) : resolve());
});

// Writes the database for the certificates in dir under work. Never throws:
// with nothing to trust, an unreadable directory or no certutil, the browser
// still starts, without the company's sites, and the result says why.
export async function prepareCompanyTrust({ dir = process.env.POGO_BROWSER_CA_DIR || DEFAULT_COMPANY_CA_DIR, work, certutil = 'certutil', run = execute } = {}) {
  let found;
  try { found = await readCompanyCertificates(dir); }
  catch (error) { return { database: null, trusted: 0, skipped: [], warning: `cannot read ${dir} (${error.code ?? 'error'})` }; }
  const { certificates, skipped } = found;
  if (!certificates.length) return { database: null, trusted: 0, skipped };
  const database = join(work, 'nssdb');
  try {
    await mkdir(database, { recursive: true, mode: 0o700 });
    await run(certutil, ['-N', '-d', `sql:${database}`, '--empty-password']);
  } catch (error) {
    await rm(database, { recursive: true, force: true }).catch(() => {});
    return { database: null, trusted: 0, skipped, warning: error.code === 'ENOENT' ? 'certutil is missing from this image' : 'certutil could not create the certificate database' };
  }
  let trusted = 0;
  for (const [index, certificate] of certificates.entries()) {
    const file = join(work, `company-${index + 1}.der`);
    try {
      await writeFile(file, certificate.der, { mode: 0o600 });
      // C: an authority that issues the company's server certificates.
      // P: a self-signed server certificate, trusted as exactly itself.
      await run(certutil, ['-A', '-d', `sql:${database}`, '-n', `pogo-company-${index + 1}`, '-t', certificate.authority ? 'C,,' : 'P,,', '-i', file]);
      trusted += 1;
    } catch { skipped.push({ file: certificate.file, reason: 'certutil refused it' }); }
    finally { await rm(file, { force: true }).catch(() => {}); }
  }
  if (!trusted) {
    await rm(database, { recursive: true, force: true }).catch(() => {});
    return { database: null, trusted, skipped };
  }
  return { database, trusted, skipped };
}

// One session's own copy, in the HOME its Chromium is started with.
export async function installCompanyTrust(database, home) {
  if (!database) return false;
  const target = join(home, '.pki', 'nssdb');
  await mkdir(target, { recursive: true, mode: 0o700 });
  for (const name of DATABASE_FILES) await copyFile(join(database, name), join(target, name));
  return true;
}
