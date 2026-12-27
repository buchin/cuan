import React, { createContext, useContext, useEffect, useState } from 'react'

export type PaletteTheme =
  | 'warm-paper'
  | 'evergreen-mist'
  | 'nordic-slate'
  | 'midnight-espresso'

export type Theme = 'dark' | 'light' | 'system' | PaletteTheme

export interface PaletteOption {
  id: PaletteTheme
  label: string
  polarity: 'light' | 'dark'
  swatch: string
  canvas: string
}

export const PALETTE_THEME_OPTIONS: readonly PaletteOption[] = [
  {
    id: 'warm-paper',
    label: 'Warm Paper',
    polarity: 'light',
    swatch: '#e3d9c6',
    canvas: '#faf6ee',
  },
  {
    id: 'evergreen-mist',
    label: 'Evergreen Mist',
    polarity: 'light',
    swatch: '#d4e2d7',
    canvas: '#f5f8f5',
  },
  {
    id: 'nordic-slate',
    label: 'Nordic Slate',
    polarity: 'light',
    swatch: '#d7e2f0',
    canvas: '#f7f9fc',
  },
  {
    id: 'midnight-espresso',
    label: 'Midnight Espresso',
    polarity: 'dark',
    swatch: '#372e28',
    canvas: '#151210',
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

      setResolvedTheme(active)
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
