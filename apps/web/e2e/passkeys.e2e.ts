import { expect, test, type Page } from '@playwright/test';

import { expectAccessible, registerMember, signIn } from './support';

const password = 'E2e-Passw0rd!';

/** Chromium's own authenticator, so the browser and the API run the whole WebAuthn ceremony. */
async function addAuthenticator(page: Page) {
  const client = await page.context().newCDPSession(page);
  await client.send('WebAuthn.enable');
  const { authenticatorId } = await client.send('WebAuthn.addVirtualAuthenticator', {
    options: {
      protocol: 'ctap2',
      ctap2Version: 'ctap2_1',
      transport: 'internal',
      hasResidentKey: true,
      hasUserVerification: true,
      isUserVerified: true,
      // Answers by itself; off, a prompt or an autofill offer stays open.
      automaticPresenceSimulation: true,
    },
  });
  return {
    simulatePresence: (enabled: boolean) =>
      client.send('WebAuthn.setAutomaticPresenceSimulation', { authenticatorId, enabled }),
    simulateUserVerification: (isUserVerified: boolean) =>
      client.send('WebAuthn.setUserVerified', { authenticatorId, isUserVerified }),
  };
}

async function openSecurity(page: Page) {
  await page.goto('/console/settings');
  await page.getByRole('tab', { name: 'Security' }).click();
  await expect(page.getByRole('button', { name: 'Add a passkey' })).toBeVisible();
}

async function signOut(page: Page) {
  await page.getByRole('banner').getByRole('button', { name: 'Profile', exact: true }).click();
  await page.getByRole('menuitem').filter({ hasText: 'Sign Out' }).click();
  await expect(page).toHaveURL(/\/login/);
}

const alert = (page: Page, text: string | RegExp) =>
  page.getByRole('alert').filter({ hasText: text });

test('a member adds a passkey, signs in with it, and manages it', async ({ page }) => {
  const authenticator = await addAuthenticator(page);
  await registerMember(page);

  await openSecurity(page);
  await page.getByRole('button', { name: 'Add a passkey' }).click();
  await expect(page.getByText('Passkey added')).toBeVisible();
  await openSecurity(page);
  await expect(page.getByText(/Never used/)).toBeVisible();
  await expectAccessible(page);

  // The same device is refused, because the options exclude its passkey.
  await page.getByRole('button', { name: 'Add a passkey' }).click();
  await expect(alert(page, 'already has a passkey')).toBeVisible();

  // Autofill signs in without a click once the authenticator answers.
  await authenticator.simulatePresence(false);
  await signOut(page);
  await page.goto('/login');
  await expect(page.getByRole('button', { name: 'Sign in with a passkey' })).toBeVisible();
  await expectAccessible(page);
  await authenticator.simulatePresence(true);
  await page.goto('/login');
  await expect(page).toHaveURL(/\/console$/);

  await openSecurity(page);
  await expect(page.getByText(/Last used/)).toBeVisible();
  await page.getByRole('button', { name: /^Rename / }).click();
  await page.getByLabel('Name', { exact: true }).fill('Work laptop');
  await page.getByRole('button', { name: 'Save' }).click();
  await expect(page.getByText('Work laptop')).toBeVisible();

  await page.getByRole('button', { name: 'Delete Work laptop' }).click();
  await expect(page.getByText(/your last passkey/)).toBeVisible();
  await page.getByRole('button', { name: 'Delete', exact: true }).click();
  await expect(page.getByText('You have no passkeys yet.')).toBeVisible();
});

test('a deleted or unverified passkey does not sign in', async ({ page }) => {
  const authenticator = await addAuthenticator(page);
  const { email } = await registerMember(page);
  await openSecurity(page);
  await page.getByRole('button', { name: 'Add a passkey' }).click();
  await expect(page.getByText('Passkey added')).toBeVisible();

  await authenticator.simulateUserVerification(false);
  await signOut(page);
  await page.getByRole('button', { name: 'Sign in with a passkey' }).click();
  await expect(alert(page, /cancelled or timed out/)).toBeVisible();
  await expect(page).toHaveURL(/\/login/);

  // The password still works after a failed passkey.
  await signIn(page, email, password);
  await expect(page).toHaveURL(/\/console$/);
  await openSecurity(page);
  await page.getByRole('button', { name: /^Delete / }).click();
  await page.getByRole('button', { name: 'Delete', exact: true }).click();
  await expect(page.getByText('You have no passkeys yet.')).toBeVisible();

  // The device still holds the key, but the account no longer knows it.
  await authenticator.simulatePresence(false);
  await signOut(page);
  await authenticator.simulateUserVerification(true);
  await authenticator.simulatePresence(true);
  const answered = page.waitForResponse(/\/api\/auth\/passkeys\/login$/);
  await page.goto('/login');
  expect((await answered).status()).toBe(401);
  // Autofill is offered again after a refusal; this authenticator would answer that at once too.
  await authenticator.simulatePresence(false);
  await expect(alert(page, 'was not accepted')).toBeVisible();
  await expect(page).toHaveURL(/\/login/);
});
