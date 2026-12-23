import { test, expect } from '@playwright/test';

const PAGE = '/compare/water/delivered-price';

test('비교 페이지: 모바일에서 가로 스크롤 없이 순위표와 구매 수량이 보인다', async ({ page }) => {
  await page.goto(`${PAGE}?min_l=24`);
  await expect(page.locator('h1')).toContainText('24L');
  await expect(page.locator('table.rank').first()).toBeVisible();
  // 첫 순위의 결제 총액, 소계, 구매 버튼이 모두 화면 안에 있다.
  await expect(page.locator('table.rank').first().getByText('소계').first()).toBeVisible();
  await expect(page.locator('table.rank').first().getByRole('link', { name: /에서 구매/ })).toBeVisible();
  const overflow = await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth);
  expect(overflow).toBeLessThanOrEqual(1);
});

test('질문 → 제휴 안내 → 결론 → 조건 → 순위표 → 근거 순서', async ({ page }) => {
  await page.goto(PAGE);
  const text = await page.locator('main').innerText();
  const order = ['제휴', '결론', '조건', '순위표', '계산 근거와 제외 사유'].map((k) => text.indexOf(k));
  expect(order.every((v) => v >= 0)).toBeTruthy();
  expect([...order].sort((a, b) => a - b)).toEqual(order);
});

test.describe('JavaScript 비활성', () => {
  test.use({ javaScriptEnabled: false });

  test('조건 폼을 제출하면 URL 로 같은 결과가 재현된다', async ({ page }) => {
    await page.goto(PAGE);
    await page.locator('input[name=min_l]').fill('24');
    await page.getByRole('button', { name: '다시 계산' }).click();
    await expect(page).toHaveURL(/min_l=24/);
    await expect(page.locator('table.rank').first().locator('caption')).toContainText('1위');
    await expect(page.locator('table.rank').first()).toContainText('가상몰 B');
  });
});

test('구매 링크는 등록된 판매처로만 이동하고 비교 조건을 유지한다', async ({ page }) => {
  await page.route('https://shop-*.example.test/**', (route) => route.fulfill({ status: 200, contentType: 'text/html', body: 'ok' }));
  await page.goto(`${PAGE}?min_l=24`);
  const href = await page.locator('table.rank a.button').first().getAttribute('href');
  expect(href).toContain('/go/');
  expect(href).toContain('min_l=24');
  await page.locator('table.rank a.button').first().click();
  await expect(page).toHaveURL(/shop-[a-c]\.example\.test/);
});
