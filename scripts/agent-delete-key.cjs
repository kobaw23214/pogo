// The key belongs to the operator, never to a login or the model's configuration.
// Deployed checks opt in with an explicit file path. Isolated trials pass their own file.
const fs = require('node:fs');

function readAgentDeleteKey(file = process.env.POGO_AGENT_DELETE_KEY_FILE) {
  if (!file) throw new Error('Temporary Agent cleanup requires POGO_AGENT_DELETE_KEY_FILE');
  let fd;
  try {
    fd = fs.openSync(file, fs.constants.O_RDONLY | fs.constants.O_NOFOLLOW | fs.constants.O_NONBLOCK);
    const stat = fs.fstatSync(fd);
    if (!stat.isFile() || (stat.mode & 0o077) || stat.size < 64 || stat.size > 66) throw new Error();
    const text = fs.readFileSync(fd, 'utf8');
    if (!/^[a-fA-F0-9]{64}\r?\n?$/.test(text)) throw new Error();
    return text.trim();
  } catch {
    throw new Error('Temporary Agent cleanup requires a readable, private agent-delete.key file');
  } finally {
    if (fd !== undefined) fs.closeSync(fd);
  }
}

module.exports = { readAgentDeleteKey };
