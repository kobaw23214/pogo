import type { ITheme } from "@xterm/xterm";

// All skins have dark terminal surfaces, even when the page uses light mode.
// Keep ANSI black dark for programs that use it as a background. xterm's
// minimumContrastRatio lifts low-contrast foregrounds on a per-cell basis.
export function terminalTheme(background: string, foreground: string): ITheme {
  return {
    background,
    foreground,
    cursor: foreground,
    cursorAccent: background,
    selectionBackground: "#83baff55",
    selectionInactiveBackground: "#83baff33",
    black: "#17191e",       brightBlack: "#9097a3",
    red: "#f17880",         brightRed: "#ff9499",
    green: "#89ce89",       brightGreen: "#a2e997",
    yellow: "#edbf73",      brightYellow: "#ffdb8d",
    blue: "#6dabfa",        brightBlue: "#8dc5ff",
    magenta: "#cb90e9",     brightMagenta: "#e3adff",
    cyan: "#5bc5cb",        brightCyan: "#80e4ed",
    white: "#c3c9d1",       brightWhite: "#ffffff",
  };
}
