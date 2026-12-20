// Access keys for accounts created in the settings' account panel: the
// account's own key (users.json "token"), which that person types into the
// sign-in page's access-key tab. Same shape the server accepts
// (web/auth.go validAccessKey): 16–128 URL-safe characters, so a key also
// works unescaped as ?token= in a link.

// pogo -gen-token's alphabet: no 0/O or 1/l/I, so a key read aloud or
// copied by hand survives.
const ALPHABET = "abcdefghjkmnpqrstuvwxyzABCDEFGHJKLMNPQRSTUVWXYZ23456789";

export const ACCESS_KEY_MIN = 16;
export const ACCESS_KEY_MAX = 128;

export function validAccessKey(key: string): boolean {
  return key.length >= ACCESS_KEY_MIN && key.length <= ACCESS_KEY_MAX && /^[A-Za-z0-9._~-]+$/.test(key);
}

// A fresh 32-character key, like pogo -gen-token. Bytes at or above the last
// whole multiple of the alphabet size are drawn again, so every character is
// equally likely.
export function generateAccessKey(
  length = 32,
  random: (bytes: Uint8Array) => Uint8Array = (bytes) => crypto.getRandomValues(bytes),
): string {
  const limit = 256 - (256 % ALPHABET.length);
  let out = "";
  while (out.length < length) {
    for (const byte of random(new Uint8Array(length))) {
      if (byte < limit && out.length < length) out += ALPHABET[byte % ALPHABET.length];
    }
  }
  return out;
}
