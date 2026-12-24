import { defineConfig } from '@playwright/test';

// The page as it is built, on a real wardend with real agents: warden-demo.
export default defineConfig({
  testDir: 'e2e',
  workers: 1, // they share one home
  use: {
    baseURL: 'http://127.0.0.1:8098/',
    launchOptions: { executablePath: process.env.CHROMIUM }, // unset: Playwright's own
  },
  webServer: {
    command: 'go run ../cmd/warden-demo -listen 127.0.0.1:8098',
    wait: { stdout: /password\s+(?<demo_password>\S+)[\s\S]*guest, (?<guest_password>\S+)/ },
  },
});
