import { defineLoader } from 'vitepress'
import { liveCounts } from './landing-data.js'

// The hero's counts at build time; the page refreshes them in the browser.
// A build with no network answers 0 and the page drops that stat rather than show a wrong one.
export interface Data {
  frameworks: number
  services: number
  plugins: number
}

declare const data: Data
export { data }

export default defineLoader({
  async load(): Promise<Data> {
    return liveCounts()
  },
})
