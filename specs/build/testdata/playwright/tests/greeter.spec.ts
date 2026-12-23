import { expect, test } from '@playwright/test';

test('the resource serves its fixture', async ({ request }) => {
  expect(process.env.CI).toBe('true');
  expect(process.env.BASE_URL).toBeTruthy();
  const response = await request.get('/hello');
  expect(response.ok()).toBeTruthy();
  const greeting = (await response.text()).trim();
  console.log(`greeter response ${greeting}`);
  expect(greeting).toBe('hello');
});
