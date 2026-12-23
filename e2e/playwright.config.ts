import { defineConfig, devices } from '@playwright/test';

// 실행 중인 서버(가상 데이터 시드 후)를 대상으로 한다. 예:
//   scripts/run.sh seed && scripts/run.sh serve &   (또는 docker compose 로 서버 기동)
//   BASE_URL=http://127.0.0.1:8080 npx playwright test
const baseURL = process.env.BASE_URL ?? 'http://127.0.0.1:8080';

export default defineConfig({
  testDir: './tests',
  timeout: 30_000,
  use: { baseURL, trace: 'retain-on-failure' },
  projects: [
    { name: 'mobile', use: { ...devices['iPhone 12'] } },
    { name: 'desktop', use: { ...devices['Desktop Chrome'] } },
  ],
});
