import type { ITerminalOptions, ITheme } from '@xterm/xterm';

export const TERMINAL_OPTIONS: ITerminalOptions = {
    allowProposedApi: true,
    allowTransparency: true,
    convertEol: true,
    cursorBlink: false,
    customGlyphs: true,
    disableStdin: true,
    fastScrollSensitivity: 10,
    fontFamily: 'ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace',
    fontSize: 12,
    fontWeight: 600,
    logLevel: 'off',
    screenReaderMode: false,
    scrollback: 10_000,
    smoothScrollDuration: 0,
} as const;

const DARK_THEME: ITheme = {
    background: '#000000',
    black: '#f4f4f5',
    blue: '#60a5fa',
    brightBlack: '#e4e4e7',
    brightBlue: '#93c5fd',
    brightCyan: '#67e8f9',
    brightGreen: '#86efac',
    brightMagenta: '#d8b4fe',
    brightRed: '#fca5a5',
    brightWhite: '#71717a',
    brightYellow: '#fde047',
    cursor: '#f4f4f5',
    cursorAccent: '#f4f4f5',
    cyan: '#22d3ee',
    foreground: '#f4f4f5',
    green: '#4ade80',
    magenta: '#c084fc',
    red: '#f87171',
    selectionBackground: 'rgba(96, 165, 250, 0.2)',
    white: '#000000',
    yellow: '#facc15',
} as const;

const LIGHT_THEME: ITheme = {
    background: '#000000',
    black: '#f4f4f5',
    blue: '#60a5fa',
    brightBlack: '#e4e4e7',
    brightBlue: '#93c5fd',
    brightCyan: '#67e8f9',
    brightGreen: '#86efac',
    brightMagenta: '#d8b4fe',
    brightRed: '#fca5a5',
    brightWhite: '#71717a',
    brightYellow: '#fde047',
    cursor: '#f4f4f5',
    cursorAccent: '#f4f4f5',
    cyan: '#22d3ee',
    foreground: '#f4f4f5',
    green: '#4ade80',
    magenta: '#c084fc',
    red: '#f87171',
    selectionBackground: 'rgba(96, 165, 250, 0.2)',
    white: '#000000',
    yellow: '#facc15',
} as const;

const DARK_SEARCH_DECORATIONS = {
    activeMatchBackground: '#AAAAAA',
    activeMatchColorOverviewRuler: '#000000',
    matchBackground: '#666666',
    matchOverviewRuler: '#000000',
} as const;

const LIGHT_SEARCH_DECORATIONS = {
    activeMatchBackground: '#555555',
    activeMatchColorOverviewRuler: '#000000',
    matchBackground: '#000000',
    matchOverviewRuler: '#000000',
} as const;

export function getSearchDecorations(isDark: boolean) {
    return isDark ? DARK_SEARCH_DECORATIONS : LIGHT_SEARCH_DECORATIONS;
}

export function getTerminalTheme(isDark: boolean): ITheme {
    return isDark ? DARK_THEME : LIGHT_THEME;
}

export function isDarkMode(theme: 'dark' | 'light' | 'system'): boolean {
    if (theme === 'dark') {
        return true;
    }

    if (theme === 'light') {
        return false;
    }

    return window.matchMedia('(prefers-color-scheme: dark)').matches;
}
