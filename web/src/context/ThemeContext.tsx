import React, { createContext, useContext, useEffect, useState } from 'react'

export type PaletteTheme =
  | 'warm-paper'
  | 'evergreen-mist'
  | 'nordic-slate'
  | 'midnight-espresso'
  | 'catppuccin-mocha'
  | 'tokyo-night'
  | 'gruvbox-dark'
  | 'dracula'
  | 'solarized-light'
  | 'monokai'
  | 'one-dark-pro'
  | 'nord'
  | 'rose-pine'
  | 'github-light'

export type Theme = 'dark' | 'light' | 'system' | PaletteTheme

export interface PaletteOption {
  id: PaletteTheme
  label: string
  polarity: 'light' | 'dark'
  font: 'geist' | 'archivo'
  swatch: string
  canvas: string
}

const PALETTE_FONT_FAMILIES = {
  geist: "'Geist Variable', ui-sans-serif, system-ui, sans-serif",
  archivo: "'Archivo Variable', 'Geist Variable', ui-sans-serif, system-ui, sans-serif",
} as const

export const PALETTE_THEME_OPTIONS: readonly PaletteOption[] = [
  {
    id: 'warm-paper',
    label: 'Warm Paper',
    polarity: 'light',
    font: 'archivo',
    swatch: '#e3d9c6',
    canvas: '#faf6ee',
  },
  {
    id: 'evergreen-mist',
    label: 'Evergreen Mist',
    polarity: 'light',
    font: 'geist',
    swatch: '#d4e2d7',
    canvas: '#f5f8f5',
  },
  {
    id: 'nordic-slate',
    label: 'Nordic Slate',
    polarity: 'light',
    font: 'archivo',
    swatch: '#d7e2f0',
    canvas: '#f7f9fc',
  },
  {
    id: 'midnight-espresso',
    label: 'Midnight Espresso',
    polarity: 'dark',
    font: 'geist',
    swatch: '#372e28',
    canvas: '#151210',
  },
  {
    id: 'catppuccin-mocha',
    label: 'Catppuccin Mocha',
    polarity: 'dark',
    font: 'geist',
    swatch: '#89b4fa',
    canvas: '#1e1e2e',
  },
  {
    id: 'tokyo-night',
    label: 'Tokyo Night',
    polarity: 'dark',
    font: 'archivo',
    swatch: '#7aa2f7',
    canvas: '#1a1b26',
  },
  {
    id: 'gruvbox-dark',
    label: 'Gruvbox Dark',
    polarity: 'dark',
    font: 'archivo',
    swatch: '#d79921',
    canvas: '#282828',
  },
  {
    id: 'dracula',
    label: 'Dracula',
    polarity: 'dark',
    font: 'geist',
    swatch: '#bd93f9',
    canvas: '#282a36',
  },
  {
    id: 'solarized-light',
    label: 'Solarized Light',
    polarity: 'light',
    font: 'archivo',
    swatch: '#1c6fa8',
    canvas: '#fdf6e3',
  },
  {
    id: 'monokai',
    label: 'Monokai',
    polarity: 'dark',
    font: 'geist',
    swatch: '#a6e22e',
    canvas: '#272822',
  },
  {
    id: 'one-dark-pro',
    label: 'One Dark Pro',
    polarity: 'dark',
    font: 'archivo',
    swatch: '#61afef',
    canvas: '#282c34',
  },
  {
    id: 'nord',
    label: 'Nord',
    polarity: 'dark',
    font: 'geist',
    swatch: '#88c0d0',
    canvas: '#2e3440',
  },
  {
    id: 'rose-pine',
    label: 'Rose Pine',
    polarity: 'dark',
    font: 'archivo',
    swatch: '#ebbcba',
    canvas: '#191724',
  },
  {
    id: 'github-light',
    label: 'GitHub Light',
    polarity: 'light',
    font: 'geist',
    swatch: '#0969da',
    canvas: '#ffffff',
  },
] as const

export interface PaletteThemeGroup {
  polarity: 'light' | 'dark'
  label: 'Light' | 'Dark'
  options: readonly PaletteOption[]
}

export const PALETTE_THEME_GROUPS: readonly PaletteThemeGroup[] = [
  {
    polarity: 'light',
    label: 'Light',
    options: PALETTE_THEME_OPTIONS.filter((option) => option.polarity === 'light'),
  },
  {
    polarity: 'dark',
    label: 'Dark',
    options: PALETTE_THEME_OPTIONS.filter((option) => option.polarity === 'dark'),
  },
] as const

const PALETTE_BY_ID = new Map<string, PaletteOption>(
  PALETTE_THEME_OPTIONS.map((option) => [option.id, option]),
)

export function isValidTheme(value: string | null | undefined): value is Theme {
  return value === 'dark' || value === 'light' || value === 'system' || (!!value && PALETTE_BY_ID.has(value))
}

export function resolveThemePolarity(theme: Theme, prefersDark: boolean): 'dark' | 'light' {
  if (theme === 'system') return prefersDark ? 'dark' : 'light'
  const palette = PALETTE_BY_ID.get(theme)
  if (palette) return palette.polarity
  return theme === 'dark' ? 'dark' : 'light'
}

interface ThemeContextType {
  theme: Theme
  resolvedTheme: 'dark' | 'light'
  setTheme: (theme: Theme) => void
  toggleTheme: () => void
}

const ThemeContext = createContext<ThemeContextType | undefined>(undefined)

const THEME_STORAGE_KEY = 'cuan-theme'

export function ThemeProvider({ children }: { children: React.ReactNode }) {
  const [theme, setThemeState] = useState<Theme>(() => {
    if (typeof window !== 'undefined') {
      try {
        const stored = localStorage.getItem(THEME_STORAGE_KEY)
        if (isValidTheme(stored)) return stored
      } catch { /* Use the device preference when storage is unavailable. */ }
    }
    return 'system'
  })

  const [resolvedTheme, setResolvedTheme] = useState<'dark' | 'light'>('light')

  useEffect(() => {
    const root = document.documentElement

    const applyTheme = () => {
      const prefersDark = window.matchMedia('(prefers-color-scheme: dark)').matches
      const active = resolveThemePolarity(theme, prefersDark)
      const palette = PALETTE_BY_ID.get(theme)

      setResolvedTheme(active)
      if (palette) {
        root.style.setProperty('--font-sans', PALETTE_FONT_FAMILIES[palette.font])
      } else {
        root.style.removeProperty('--font-sans')
      }
      if (active === 'dark') {
        root.classList.add('dark')
      } else {
        root.classList.remove('dark')
      }

      if (PALETTE_BY_ID.has(theme)) {
        root.setAttribute('data-theme', theme)
      } else {
        root.removeAttribute('data-theme')
      }
    }

    applyTheme()

    if (theme === 'system') {
      const mediaQuery = window.matchMedia('(prefers-color-scheme: dark)')
      const listener = () => applyTheme()
      mediaQuery.addEventListener('change', listener)
      return () => mediaQuery.removeEventListener('change', listener)
    }
  }, [theme])

  const setTheme = (newTheme: Theme) => {
    try {
      localStorage.setItem(THEME_STORAGE_KEY, newTheme)
    } catch { /* Keep the in-memory theme choice when storage is unavailable. */ }
    setThemeState(newTheme)
  }

  const toggleTheme = () => {
    const nextTheme = resolvedTheme === 'dark' ? 'light' : 'dark'
    setTheme(nextTheme)
  }

  return (
    <ThemeContext.Provider value={{ theme, resolvedTheme, setTheme, toggleTheme }}>
      {children}
    </ThemeContext.Provider>
  )
}

export function useTheme() {
  const context = useContext(ThemeContext)
  if (!context) {
    throw new Error('useTheme must be used within a ThemeProvider')
  }
  return context
}
