import { spawn } from 'node:child_process';
import { readFile } from 'node:fs/promises';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const secretNames = [
  'ADMIN_USERNAME_HASH',
  'ADMIN_PASSWORD_HASH',
  'ADMIN_MASTER_KEY_HASH',
];
const projectRoot = path.dirname(fileURLToPath(import.meta.url));
const varsPath = path.join(projectRoot, '.dev.vars');

function parseVars(contents) {
  const vars = new Map();
  for (const line of contents.split(/\r?\n/)) {
    const separator = line.indexOf('=');
    if (separator <= 0 || line.trimStart().startsWith('#')) continue;

    const name = line.slice(0, separator).trim();
    let value = line.slice(separator + 1).trim();
    if (value.startsWith('"')) {
      try {
        value = JSON.parse(value);
      } catch {
        throw new Error(`Invalid quoted value for ${name} in .dev.vars.`);
      }
    }
    vars.set(name, value);
  }
  return vars;
}

function validateHash(name, value) {
  const match = /^pbkdf2\$(\d+)\$([A-Za-z0-9_-]+)\$([A-Za-z0-9_-]+)$/.exec(value ?? '');
  const rounds = match ? Number(match[1]) : 0;
  if (!match || rounds < 10000 || rounds > 100000) {
    throw new Error(`${name} is missing or is not a supported PBKDF2 hash in .dev.vars.`);
  }
}

async function putSecret(name, value) {
  const command = process.platform === 'win32'
    ? process.env.ComSpec || 'cmd.exe'
    : 'npx';
  const args = process.platform === 'win32'
    ? ['/d', '/s', '/c', `npx.cmd wrangler secret put ${name}`]
    : ['wrangler', 'secret', 'put', name];
  const child = spawn(command, args, { stdio: ['pipe', 'inherit', 'inherit'] });
  child.stdin.end(`${value}\n`);

  const exitCode = await new Promise((resolve, reject) => {
    child.once('error', reject);
    child.once('close', resolve);
  });
  if (exitCode !== 0) {
    throw new Error(`Cloudflare rejected ${name}; no secret value was displayed.`);
  }
}

let contents;
try {
  contents = await readFile(varsPath, 'utf8');
} catch (error) {
  if (error.code === 'ENOENT') {
    throw new Error('Missing .dev.vars. Configure the three admin hashes locally first.');
  }
  throw error;
}

const vars = parseVars(contents);
for (const name of secretNames) validateHash(name, vars.get(name));

for (const name of secretNames) {
  await putSecret(name, vars.get(name));
  process.stdout.write(`Configured ${name} in Cloudflare.\n`);
}

process.stdout.write('All required admin hash secrets are configured.\n');
