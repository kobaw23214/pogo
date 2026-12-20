// Account mode for the trial instance: group conversations need accounts.
// Makes <workdir>/home/users.json with the binary's own helpers (-gen-token,
// -hash-password), the way cmd/room-eval does, and keeps each account's token
// in <workdir>/accounts/<name>.token for the other scripts to read.
// Everything here is a test value for this throwaway instance; it goes away
// with the working directory.
// Usage: node accounts.cjs <workdir> <name,name,...>
const fs = require("fs");
const path = require("path");
const crypto = require("crypto");
const { execFileSync } = require("child_process");

const [work, list] = process.argv.slice(2);
if (!work || !list) { console.error("usage: node accounts.cjs <workdir> <name,name,...>"); process.exit(1); }
const names = list.split(",").map((name) => name.trim()).filter(Boolean);
if (!names.length || names.some((name) => !/^[a-z][a-z0-9_-]{1,31}$/.test(name))) {
  console.error("account names: lowercase letters, digits, - and _, starting with a letter"); process.exit(1);
}

const bin = path.join(work, "pogo-bin");
const home = path.join(work, "home");
const dir = path.join(work, "accounts");
const usersFile = path.join(home, "users.json");
fs.mkdirSync(dir, { recursive: true, mode: 0o700 });

/** One of the binary's print-and-exit helpers; the JSON line it prints last. */
function helper(flag, stdin) {
  const out = execFileSync(bin, [flag], { input: stdin || "", env: { ...process.env, HOME: home }, encoding: "utf8" });
  const lines = out.trim().split("\n");
  return JSON.parse(lines[lines.length - 1]);
}

let users = [];
try { users = JSON.parse(fs.readFileSync(usersFile, "utf8")).users || []; } catch { /* first run */ }
const known = new Map(users.map((user) => [user.username, user]));
const next = [];
for (const name of names) {
  const tokenFile = path.join(dir, `${name}.token`);
  // The password is a test value too, kept beside the token for e2e.cjs's
  // sign-in case; the other scripts reach the accounts by token.
  const passwordFile = path.join(dir, `${name}.password`);
  let user = known.get(name);
  if (!user || !user.token || !fs.existsSync(tokenFile) || !fs.existsSync(passwordFile)) {
    const token = (user && user.token && fs.existsSync(tokenFile)) ? user.token : helper("-gen-token").token;
    const password = crypto.randomBytes(16).toString("hex");
    const hash = helper("-hash-password", password + "\n").hash;
    if (!token || !hash) { console.error(`could not make the account "${name}"`); process.exit(1); }
    user = { ...(user || {}), username: name, hash, token };
    fs.writeFileSync(tokenFile, token + "\n", { mode: 0o600 });
    fs.writeFileSync(passwordFile, password + "\n", { mode: 0o600 });
  }
  next.push(user);
}
fs.writeFileSync(usersFile, JSON.stringify({ users: next }, null, 2) + "\n", { mode: 0o600 });
fs.writeFileSync(path.join(work, "accounts.json"), JSON.stringify({ accounts: names }, null, 1) + "\n");
console.log(`accounts: ${names.join(", ")} (tokens in ${dir})`);
