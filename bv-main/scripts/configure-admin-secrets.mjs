import { pbkdf2Sync, randomBytes } from 'node:crypto';
import { spawn } from 'node:child_process';
import { readFile, writeFile } from 'node:fs/promises';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const names = ['ADMIN_USERNAME_HASH', 'ADMIN_PASSWORD_HASH', 'ADMIN_MASTER_KEY_HASH'];
const iterations = 100000;

function hashSecret(value, rounds = 100000) {
  const salt = randomBytes(16);
  const hash = pbkdf2Sync(value, salt, rounds, 32, 'sha256');
  return `pbkdf2$${rounds}$${salt.toString('base64url')}$${hash.toString('base64url')}`;
}

function readHidden(prompt) {
  if (!process.stdin.isTTY || typeof process.stdin.setRawMode !== 'function') {
    throw new Error('Run this command in an interactive terminal so secrets are not echoed.');
  }

  return new Promise((resolve, reject) => {
    let value = '';
    const input = process.stdin;
    process.stdout.write(prompt);
    input.setRawMode(true);
    input.resume();

    const finish = (error) => {
      input.removeListener('data', onData);
      input.setRawMode(false);
      input.pause();
      process.stdout.write('\n');
      if (error) reject(error);
      else resolve(value);
    };

    const onData = (chunk) => {
      for (const byte of chunk) {
        if (byte === 3) {
          finish(new Error('Cancelled.'));
          return;
        }
        if (byte === 13 || byte === 10) {
          finish();
          return;
        }
        if (byte === 8 || byte === 127) {
          value = value.slice(0, -1);
        } else if (byte >= 32 && byte <= 126) {
          value += String.fromCharCode(byte);
        }
      }
    };

    input.on('data', onData);
  });
}

async function setCloudflareSecret(name, value) {
  const command = process.platform === 'win32' ? process.env.ComSpec || 'cmd.exe' : 'npx';
  const args = process.platform === 'win32'
    ? ['/d', '/s', '/c', `npx.cmd wrangler secret put ${name}`]
    : ['wrangler', 'secret', 'put', name];
  const child = spawn(command, args, { stdio: ['pipe', 'inherit', 'inherit'] });
  child.stdin.end(`${value}\n`);

  const code = await new Promise((resolve, reject) => {
    child.once('error', reject);
    child.once('close', resolve);
  });
  if (code !== 0) throw new Error(`Failed to configure ${name}.`);
}

const username = (await readHidden('Admin username: ')).trim().toLowerCase();
const password = (await readHidden('Admin password: ')).trim();
const masterKey = await readHidden('Admin master key (20+ characters): ');
if (!username || username.length > 128 || !password || password.length > 512 || masterKey.length < 20 || masterKey.length > 512) {
  throw new Error('Username and password are required and within length limits; the master key must be 20–512 characters.');
}

const hashedValues = [hashSecret(username), hashSecret(password), hashSecret(masterKey, iterations)];
if (process.argv.includes('--local')) {
  const varsPath = path.join(path.dirname(fileURLToPath(import.meta.url)), '..', '.dev.vars');
  let existing = '';
  try {
    existing = await readFile(varsPath, 'utf8');
  } catch (error) {
    if (error.code !== 'ENOENT') throw error;
  }
  const updatedNames = new Set([...names, 'ADMIN_USERNAME', 'ADMIN_PASSWORD']);
  const preservedLines = existing.split(/\r?\n/).filter(line => {
    const key = line.slice(0, line.indexOf('='));
    return !updatedNames.has(key);
  });
  const values = names.map((name, index) => `${name}=${JSON.stringify(hashedValues[index])}`);
  await writeFile(varsPath, [...preservedLines, ...values].filter(Boolean).join('\n') + '\n', { mode: 0o600 });
  process.stdout.write('Hashed admin credentials saved to the ignored .dev.vars file.\n');
} else {
  for (let index = 0; index < names.length; index += 1) {
    await setCloudflareSecret(names[index], hashedValues[index]);
  }
  process.stdout.write('Hashed admin credentials configured as Cloudflare Worker secrets.\n');
}
