/**
 * A saved secret, as the browser sees it.
 *
 * The server sends no saved credential back. Where one sits — a header named
 * for one, a token, the password or a key inside an address — its answer
 * carries SAVED_SECRET instead, and a save or a connection test that sends
 * the stand-in back gets the value on the server put in its place
 * (web/secretmask.go). So a field that holds the stand-in means "keep what is
 * saved"; any other text replaces it, and an empty field removes it.
 *
 * The stand-in is never something to show in an input: a field full of
 * asterisks looks editable and is not. SecretField.vue shows it as "Saved"
 * with a way to replace it.
 */
export const SAVED_SECRET = "********";

/** The field holds a saved value the browser was not shown. */
export function isSavedSecret(value: string | null | undefined): boolean {
  return value === SAVED_SECRET;
}

/** Somewhere in this text — an address, a line of arguments, a block of JSON —
 *  a saved value is standing in. */
export function holdsSavedSecret(value: string | null | undefined): boolean {
  return !!value && value.includes(SAVED_SECRET);
}

/**
 * A shell variable named after the thing a secret belongs to: "X-Api-Key"
 * gives X_API_KEY. For a command that leaves the page — it names the variable
 * to set, since the value is not here to write.
 */
export function secretVariable(name: string, fallback = "SECRET"): string {
  const stem = name.trim().toUpperCase().replace(/[^A-Z0-9]+/g, "_").replace(/^_+|_+$/g, "");
  if (!stem) return fallback;
  return /^[0-9]/.test(stem) ? `_${stem}` : stem;
}

/** The provider entries a save renamed, as {new name: saved name}: where the
 *  server finds the hidden values of a row whose name no longer matches. */
export function renamedFrom(rows: readonly { name: string; savedName: string }[]): Record<string, string> {
  const out: Record<string, string> = {};
  for (const row of rows) {
    const name = row.name.trim();
    if (name && row.savedName && row.savedName !== name) out[name] = row.savedName;
  }
  return out;
}
