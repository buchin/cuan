import { createContext, useContext, useEffect, useState } from 'react'

export type Theme = 'light' | 'dark'

export const THEME_OPTIONS = [
  {
    id: 'light' as const,
    label: 'Light',
    description: 'Classic Things 3',
    swatch: '#2f6fe4',
    surface: '#ffffff',
  },
  {
    id: 'dark' as const,
    label: 'Dark',
    description: 'Warm Charcoal',
    swatch: '#2f6fe4',
    surface: '#161412',
  },
] as const

const LEGACY_DARK_THEMES = new Set([
  'dark',
  'midnight-espresso',
  'catppuccin-mocha',
  'tokyo-night',
  'gruvbox-dark',
  'dracula',
  'monokai',
  'one-dark-pro',
  'nord',
  'rose-pine',
])

const LEGACY_LIGHT_THEMES = new Set([
  'light',
  'warm-paper',
  'evergreen-mist',
  'nordic-slate',
  'solarized-light',
  'github-light',
])

export function isValidTheme(value: string | null | undefined): value is Theme {
  return value === 'light' || value === 'dark'
}

export function migrateStoredTheme(value: string | null | undefined): Theme {
  if (value === 'dark' || (value && LEGACY_DARK_THEMES.has(value))) return 'dark'
  if (value === 'light' || (value && LEGACY_LIGHT_THEMES.has(value))) return 'light'
  return 'light'
}

export function resolveThemePolarity(theme: Theme): 'dark' | 'light' {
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
        if (stored) {
          const migrated = migrateStoredTheme(stored)
          if (migrated !== stored) {
            localStorage.setItem(THEME_STORAGE_KEY, migrated)
          }
          return migrated
        }
      } catch {
        return 'light'
      }
    }
    return 'light'
  })

  const resolvedTheme: 'dark' | 'light' = resolveThemePolarity(theme)

  useEffect(() => {
    const root = window.document.documentElement
    root.classList.remove('light', 'dark')
    root.classList.add(resolvedTheme)
    root.removeAttribute('data-theme')
    root.style.colorScheme = resolvedTheme

    const themeColor = resolvedTheme === 'dark' ? '#161412' : '#ffffff'
    const metaThemeColor = window.document.querySelector('meta[name="theme-color"]')
    if (metaThemeColor) {
      metaThemeColor.setAttribute('content', themeColor)
    }
  }, [resolvedTheme])

  const setTheme = (newTheme: Theme) => {
    try {
      localStorage.setItem(THEME_STORAGE_KEY, newTheme)
    } catch {
      /* Keep the in-memory theme choice when storage is unavailable. */
    }
    setThemeState(newTheme)
  }

  const toggleTheme = () => {
    setTheme(resolvedTheme === 'dark' ? 'light' : 'dark')
  }

  return (
    <ThemeContext.Provider value={{ theme, resolvedTheme, setTheme, toggleTheme }}>
      {children}
    </ThemeContext.Provider>
  )
}

export function useTheme() {
  const context = useContext(ThemeContext)
  if (context === undefined) {
    throw new Error('useTheme must be used within a ThemeProvider')
  }
  return context
}
