import { onScopeDispose, ref, type Ref } from "vue";
import { signedInBefore } from "@/api/client";

/**
 * Whether this page is signed in, as far as the page itself can tell: the
 * server has taken its sign-in on this load, or took it on an earlier load of
 * the tab and has not said otherwise since. api/client.ts keeps that note and
 * announces each change ("pogo:signed-in").
 *
 * It is for what the app's root asks for on its own — the icon library, what
 * waits on the user. A visitor on the landing page, or someone standing at a
 * gate, is not signed in, and asking would only be refused: one error in the
 * console per request, before the page has shown anything.
 *
 * `onSignIn` runs each time the page goes from not signed in to signed in.
 */
export function useSignedIn(onSignIn?: () => void): Readonly<Ref<boolean>> {
  const signedIn = ref(signedInBefore());
  if (typeof window === "undefined") return signedIn;
  const changed = (event: Event) => {
    const now = (event as CustomEvent<{ signedIn?: boolean }>).detail?.signedIn === true;
    if (now === signedIn.value) return;
    signedIn.value = now;
    if (now) onSignIn?.();
  };
  window.addEventListener("pogo:signed-in", changed);
  onScopeDispose(() => window.removeEventListener("pogo:signed-in", changed));
  return signedIn;
}
