export const LANGUAGE_STORAGE_KEY = 'cuan-language'
export const TERMINAL_PIN_STORAGE_KEY = 'cuan_terminal_pin'

export function taskLaunchStorageKey(taskId: string): string {
  return `cuan-task-launch:${taskId}`
}
