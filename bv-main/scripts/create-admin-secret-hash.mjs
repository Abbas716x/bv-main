import { pbkdf2Sync, randomBytes } from 'node:crypto';

let masterSecret;
if (process.argv.includes('--stdin')) {
  const chunks = [];
  for await (const chunk of process.stdin) chunks.push(chunk);
  masterSecret = Buffer.concat(chunks).toString('utf8').replace(/[\r\n]+$/, '');
  if (masterSecret.length < 20 || masterSecret.length > 512) {
    throw new Error('The master key must be between 20 and 512 characters.');
  }
} else {
  masterSecret = randomBytes(32).toString('base64url');
}

const salt = randomBytes(16);
const iterations = 100000;
const hash = pbkdf2Sync(masterSecret, salt, iterations, 32, 'sha256');

const encodedHash = `pbkdf2$${iterations}$${salt.toString('base64url')}$${hash.toString('base64url')}`;
if (process.argv.includes('--stdin')) {
  console.log(encodedHash);
} else {
  console.log('Save this master key in a password manager; it is shown only once:');
  console.log(masterSecret);
  console.log('\nStore this hash as ADMIN_MASTER_KEY_HASH (never store the key itself):');
  console.log(encodedHash);
}
