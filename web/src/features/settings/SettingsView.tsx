import { useMediaQuery } from '../../hooks/useMediaQuery'
import { DetailLayout } from '../../components/layout/DetailLayout'
import { GeneralSettings } from './GeneralSettings'
import { IntegrationOverview } from './IntegrationOverview'
import { GitHubIntegration } from './GitHubIntegration'
import { IntegrationsView } from './IntegrationsView'
import { ResendSettingsCard } from './ResendSettingsCard'
import { InstaboxIntegration } from './InstaboxIntegration'
import { SharedEnvSection } from './SharedEnvSection'
import { ProjectSettings } from './ProjectSettings'
import { ProfileSettings } from './ProfileSettings'
import { NotificationSettings } from './NotificationSettings'
export { GeneralSettings } from './GeneralSettings'
import { SchedulesView } from '../schedules/SchedulesView'
import {
  useLanguage,
  type LanguagePreference,
} from '../../context/LanguageContext'
import { useEffect, useRef } from 'react'
import { useLocation } from 'react-router-dom'
import type { Project } from '../../api/types'
import { PALETTE_THEME_GROUPS, useTheme } from '../../context/ThemeContext'
import { AppsSkillsView } from './AppsSkillsView'
import { ExtensionsSettingsCard } from './ExtensionsSettingsCard'
import { AgentSettingsView } from '../agents/AgentSettingsView'
import { TeamMembersView } from '../team/TeamMembersView'
import { AgentMemoryView } from './AgentMemoryView'
import { Select } from '../../components/ui/forms'
import { SettingsMasterNav } from './SettingsMasterNav'
import { GroupedSection, GroupedRow } from '../../components/layout/GroupedSection'

interface SettingsViewProps {
  createAgentRequested?: boolean
  onCreateAgentHandled?: () => void
  embeddedProject?: boolean
  activeProject?: Project
  projects?: Project[]
  onAgentAdded?: () => void
  onProjectUpdated?: () => Promise<void>
  onDeleteProject?: (id: string) => Promise<void>
}

export function SettingsView({
  createAgentRequested = false,
  onCreateAgentHandled,
  activeProject,
  embeddedProject = false,
  projects = [],
  onAgentAdded: _onAgentAdded,
  onDeleteProject,
  onProjectUpdated,
}: SettingsViewProps) {
  const { t, preference, setPreference } = useLanguage()
  const location = useLocation()
  const { theme, setTheme } = useTheme()
  const desktop = useMediaQuery('(min-width: 1024px)')
  const detailRef = useRef<HTMLElement | null>(null)

  const rawSubSection = location.pathname.split('/')[2]
  const hasExplicitSection = Boolean(rawSubSection)
  const isAccount = location.pathname.startsWith('/account')
  const section = rawSubSection || (isAccount ? 'profile' : 'general') // fallback: rawSubSection || 'general'

  useEffect(() => {
    if (location.hash === '#install-cuan' && section === 'general') {
      document
        .getElementById('install-cuan')
        ?.scrollIntoView({ block: 'start' })
      return
    }
    const el = detailRef.current
    if (!el) return
    el.scrollTop = 0
    let parent = el.parentElement
    while (parent) {
      const oy = getComputedStyle(parent).overflowY
      if (oy === 'auto' || oy === 'scroll') {
        parent.scrollTop = 0
      }
      parent = parent.parentElement
    }
  }, [location.pathname, location.hash, section])

  if (activeProject) {
    return (
      <ProjectSettings
        key={activeProject.id}
        project={activeProject}
        embedded={embeddedProject}
        onUpdated={onProjectUpdated}
        onArchive={onDeleteProject}
      />
    )
  }

  return (
    <div className="mx-auto w-full min-h-[calc(100vh-4rem)] lg:grid lg:grid-cols-[256px_minmax(0,1fr)]">
      {/* Settings index uses the same single-column canvas as other pages. */}
      <section
        className={hasExplicitSection ? 'hidden lg:block lg:p-4' : 'block p-4 md:p-6 lg:p-4'}
      >
        <div className="space-y-6 lg:sticky lg:top-4 lg:max-h-[calc(100dvh-7rem)] lg:overflow-y-auto">
          <SettingsMasterNav
            currentSection={hasExplicitSection || desktop ? section : ''}
            isAccount={isAccount}
          />
        </div>
      </section>

      {/* Detail Content (Kanan) - flex-1 min-w-0 max-w-4xl */}
      <main
        ref={detailRef}
        className={`flex-1 min-w-0 overflow-y-auto p-4 md:p-6 ${
          !hasExplicitSection ? 'hidden lg:block' : 'block'
        }`}
      >
        <DetailLayout
          description={t(({ general: 'Application status, updates, and installation.', memory: 'Review learned brand guidelines, copywriting style, and workflow preferences.', schedules: 'Automated recurring background routines.', appearance: 'Theme modes, interface language, and display.', notifications: 'Choose which updates reach you and when.', profile: 'Manage your profile and sign-in details.', team: 'Manage human staff, members, and collaborators', integrations: 'Connect the services your projects need.', secrets: 'Encrypted credentials inherited by all projects.', 'apps-skills': 'Apps and capabilities available to your assistant.' } as Record<string,string>)[section] || '')}>
          {section === 'profile' ? (
            <ProfileSettings />
          ) : section === 'team' ? (
            <TeamMembersView showHeading={false} />
          ) : section === 'agent' || section === 'agents' || section === 'ai-providers' ? (
            <AgentSettingsView
              showHeading={false}
              createBrainRequested={createAgentRequested}
              onCreateBrainHandled={onCreateAgentHandled}
            />
          ) : section === 'memory' ? (
            <AgentMemoryView showHeading={false} />
          ) : section === 'schedules' ? (
            <SchedulesView embedded />
          ) : section === 'notifications' ? (
            <NotificationSettings />
          ) : section === 'secrets' ? (
            <SharedEnvSection />
          ) : section === 'integrations' ? (
            location.pathname.split('/')[3] === 'github' ? <GitHubIntegration /> : location.pathname.split('/')[3] === 'live-chat' ? <IntegrationsView /> : location.pathname.split('/')[3] === 'resend' ? <ResendSettingsCard /> : location.pathname.split('/')[3] === 'instabox' ? <InstaboxIntegration /> : <IntegrationOverview />
          ) : section === 'apps-skills' ? (
            <div className="space-y-6">
              <ExtensionsSettingsCard />
              <AppsSkillsView showHeading={false} />
            </div>
          ) : section === 'appearance' ? (
            /* Apple / Things 3 Inset Grouped Rows for Appearance */
            <div className="space-y-6">
              <GroupedSection
                title={t('Interface & Language')}
                description={t('Preferences for language and visual display modes.')}
                footerNote={t('Changes apply immediately across all workspace views.')}
              >
                <GroupedRow
                  label={t('Language')}
                  description={t(
                    'Choose your interface language. Conversation content stays unchanged.',
                  )}
                  control={
                    <Select
                      id="interface-language"
                      aria-label={t('Language')}
                      className="w-44 sm:w-52"
                      value={preference}
                      onChange={(e) =>
                        setPreference(e.target.value as LanguagePreference)
                      }
                    >
                      <option value="auto">{t('Auto (browser language)')}</option>
                      <option value="en">{t('English')}</option>
                      <option value="id">Bahasa Indonesia</option>
                    </Select>
                  }
                />
                <GroupedRow
                  label={t('Appearance')}
                  description={t(
                    'Cuan follows your preference. Your choice is saved in this browser.',
                  )}
                  control={
                    <div className="flex items-center gap-1.5">
                      {(['light', 'dark', 'system'] as const).map((id) => (
                        <button
                          key={id}
                          type="button"
                          aria-pressed={theme === id}
                          onClick={() => setTheme(id)}
                          className={`action-secondary text-xs px-2.5 py-1 ${
                            theme === id ? 'bg-accent font-semibold ring-2 ring-ring' : ''
                          }`}
                        >
                          {
                            { light: t('Light'), dark: t('Dark'), system: t('System') }[
                              id
                            ]
                          }
                        </button>
                      ))}
                    </div>
                  }
                />
                <GroupedRow
                  label={t('Theme')}
                  className="sm:flex-col sm:items-stretch"
                  controlClassName="sm:w-full"
                  control={
                    <div className="flex w-full flex-col gap-3">
                      {PALETTE_THEME_GROUPS.map((group) => (
                        <div
                          key={group.polarity}
                          role="group"
                          aria-label={t(group.label)}
                          data-testid={`theme-group-${group.polarity}`}
                          className="space-y-1.5"
                        >
                          <div className="text-[11px] font-medium text-muted-foreground">
                            {t(group.label)}
                          </div>
                          <div className="flex flex-wrap items-center gap-1.5">
                            {group.options.map((palette) => (
                              <button
                                key={palette.id}
                                type="button"
                                data-testid={`theme-palette-${palette.id}`}
                                aria-pressed={theme === palette.id}
                                onClick={() => setTheme(palette.id)}
                                className={`action-secondary inline-flex items-center gap-1.5 text-xs px-2.5 py-1 ${
                                  theme === palette.id
                                    ? 'bg-accent font-semibold ring-2 ring-ring'
                                    : ''
                                }`}
                              >
                                <span
                                  aria-hidden="true"
                                  className="inline-block h-3 w-3 shrink-0 rounded-full border border-border"
                                  style={{ backgroundColor: palette.swatch }}
                                />
                                <span>{t(palette.label)}</span>
                              </button>
                            ))}
                          </div>
                        </div>
                      ))}
                    </div>
                  }
                />
              </GroupedSection>
            </div>
          ) : (
            <GeneralSettings projects={projects} />
          )}
        </DetailLayout>
      </main>
    </div>
  )
}
