export { LANGUAGE_STORAGE_KEY } from '../api/client'
export const TERMINAL_PIN_STORAGE_KEY = 'cuan_terminal_pin'

export function taskLaunchStorageKey(taskId: string): string {
  return `cuan-task-launch:${taskId}`
}
