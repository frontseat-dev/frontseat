import { chromium, expect, test } from '@playwright/test';
test('navigate and interact', async () => {
  const browser = await chromium.connectOverCDP(process.env.BROWSER_URL!);
  try {
    const page = await browser.newPage();
    await page.goto(process.env.BASE_URL!);
    const button = page.getByRole('button');
    await expect(button).toHaveText('hello');
    await button.click();
    await expect(button).toHaveText('42');
  } finally { await browser.close(); }
});
