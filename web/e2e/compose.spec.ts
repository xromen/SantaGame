import { expect, test, type APIRequestContext, type Page } from '@playwright/test';

const appUrl = process.env.E2E_BASE_URL || 'http://localhost:13000';
const mailpitUrl = process.env.MAILPIT_API_URL || 'http://localhost:18025';
const password = 'WinterGift!2026';

type Participant = {
  firstName: string;
  lastName: string;
  gender: 'male' | 'female';
  email: string;
  wants: string;
  avoids: string;
};

type MailSummary = {
  ID?: string;
  id?: string;
  Subject?: string;
  subject?: string;
  To?: Array<{ Address?: string; address?: string }> | string[];
  to?: Array<{ Address?: string; address?: string }> | string[];
};

type FullMail = MailSummary & { Text?: string; text?: string; HTML?: string; html?: string };

function fullName(person: Participant) {
  return `${person.firstName} ${person.lastName}`;
}

async function register(page: Page, person: Participant, expectGreeting = true) {
  await page.getByLabel('Имя').fill(person.firstName);
  await page.getByLabel('Фамилия').fill(person.lastName);
  await page.getByLabel('Пол').selectOption(person.gender);
  await page.getByLabel('Дата рождения').fill('1990-01-01');
  await page.getByLabel('Электронная почта').fill(person.email);
  await page.getByLabel('Пароль').fill(password);
  await page.getByRole('button', { name: 'Создать аккаунт' }).click();
  if (expectGreeting) await expect(page.getByRole('heading', { name: `Привет, ${person.firstName}!` })).toBeVisible();
}

async function saveWishlist(page: Page, gameId: string, person: Participant) {
  await page.goto(`/games/${gameId}/wishlist`);
  await page.getByLabel('Что вы хотите получить').fill(person.wants);
  await page.getByLabel('Что точно не хочется получить').fill(person.avoids);
  await page.getByRole('button', { name: 'Сохранить вишлист' }).click();
  await expect(page).toHaveURL(new RegExp(`/games/${gameId}$`));
  await expect(page.getByText('Вы готовы к жеребьёвке')).toBeVisible();
}

async function registerFromInvite(page: Page, inviteUrl: string, person: Participant, gameName: string, gameId: string) {
  await page.goto(inviteUrl);
  await expect(page.getByRole('heading', { name: `«${gameName}»` })).toBeVisible();
  await page.getByRole('button', { name: 'Да, присоединиться' }).click();
  await page.getByRole('link', { name: 'Создать аккаунт' }).click();
  await expect(page.getByRole('heading', { name: 'Создать аккаунт' })).toBeVisible();
  const acceptResponse = page.waitForResponse((response) =>
    response.request().method() === 'POST' && new URL(response.url()).pathname.endsWith('/accept'),
  );
  await register(page, person, false);
  const accepted = await acceptResponse;
  expect(accepted.status()).toBe(200);
  await expect(page).toHaveURL(new RegExp(`/games/${gameId}/wishlist$`));
  await expect(page).not.toHaveURL(/invite/);
  await expect(page.getByRole('heading', { name: gameName, level: 1 })).toBeVisible();
  await expect(page.getByRole('heading', { name: 'Что подарить?' })).toBeVisible();
}

async function fetchJson<T>(page: Page, path: string): Promise<T> {
  const response = await page.context().request.get(new URL(`/api${path}`, appUrl).toString());
  expect(response.status(), `GET ${path}`).toBe(200);
  return await response.json() as T;
}

function mailRecipients(message: MailSummary): string[] {
  const to = message.To ?? message.to ?? [];
  if (typeof to === 'string') return [to.toLowerCase()];
  return to.map((entry) => typeof entry === 'string' ? entry.toLowerCase() : (entry.Address ?? entry.address ?? '').toLowerCase());
}

function mailSubject(message: MailSummary): string {
  return message.Subject ?? message.subject ?? '';
}

async function listMail(request: APIRequestContext): Promise<MailSummary[]> {
  const response = await request.get(`${mailpitUrl}/api/v1/messages?start=0&limit=100`);
  expect(response.status(), 'Mailpit messages API').toBe(200);
  const body = await response.json() as { messages?: MailSummary[]; Messages?: MailSummary[] };
  return body.messages ?? body.Messages ?? [];
}

async function getMail(request: APIRequestContext, summary: MailSummary): Promise<FullMail> {
  const id = summary.ID ?? summary.id;
  expect(id, 'Mailpit message ID').toBeTruthy();
  const response = await request.get(`${mailpitUrl}/api/v1/message/${encodeURIComponent(id!)}`);
  expect(response.status(), `Mailpit message ${id}`).toBe(200);
  return await response.json() as FullMail;
}

async function waitForMail(request: APIRequestContext, matcher: (message: MailSummary) => boolean) {
  await expect.poll(async () => (await listMail(request)).filter(matcher).length, {
    timeout: 45_000,
    intervals: [500, 1_000, 2_000],
    message: 'ожидание письма в Mailpit',
  }).toBeGreaterThan(0);
  return (await listMail(request)).find(matcher)!;
}

async function detailsOf(mail: FullMail): Promise<string> {
  return `${mail.Text ?? mail.text ?? ''}\n${mail.HTML ?? mail.html ?? ''}`;
}

test('Compose: регистрация, invite auto-join, готовность, взаимное исключение, жеребьёвка и письма Mailpit', async ({ browser, page, request }) => {
  const contextA = await browser.newContext();
  const contextB = await browser.newContext();
  const contextC = await browser.newContext();
  const friendPageA = await contextA.newPage();
  const friendPageB = await contextB.newPage();
  const friendPageC = await contextC.newPage();
  const mailpit = request;
  const run = `${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 7)}`;
  const people: Participant[] = [
    { firstName: 'Анна', lastName: `Морозова${run.slice(-2)}`, gender: 'female', email: `santa-e2e-${run}-owner@example.test`, wants: `Набор чая owner ${run}`, avoids: `Не дарить свечи owner ${run}` },
    { firstName: 'Борис', lastName: `Лесной${run.slice(-2)}`, gender: 'male', email: `santa-e2e-${run}-friend-a@example.test`, wants: `Настольная игра friend-a ${run}`, avoids: `Не дарить сладости friend-a ${run}` },
    { firstName: 'Вера', lastName: `Снегова${run.slice(-2)}`, gender: 'female', email: `santa-e2e-${run}-friend-b@example.test`, wants: `Книга friend-b ${run}`, avoids: `Не дарить кружки friend-b ${run}` },
    { firstName: 'Глеб', lastName: `Северный${run.slice(-2)}`, gender: 'male', email: `santa-e2e-${run}-friend-c@example.test`, wants: `Набор карандашей friend-c ${run}`, avoids: `Не дарить парфюм friend-c ${run}` },
  ];
  const [creator, friendA, friendB, friendC] = people;

  try {
    await page.goto('/register');
    await register(page, creator);

    await page.goto('/create-game');
    const gameName = `E2E Secret Santa ${run}`;
    await page.getByLabel('Название игры').fill(gameName);
    await page.getByRole('button', { name: 'Создать игру' }).click();
    await expect(page.getByRole('heading', { name: gameName, level: 1 })).toBeVisible();
    const gameId = new URL(page.url()).pathname.match(/^\/games\/([^/]+)(?:\/wishlist)?$/)?.[1];
    expect(gameId, 'game ID in SPA route').toBeTruthy();

    await saveWishlist(page, gameId!, creator);
    await page.goto(`/games/${gameId}/participants`);
    await expect(page.getByText('1 из 1 готовы')).toBeVisible();
    await page.getByRole('button', { name: 'Создать ссылку' }).click();
    const inviteUrl = await page.getByLabel('Ссылка-приглашение').inputValue();
    expect(inviteUrl).toMatch(/^http:\/\/localhost:13000\/invite\/[A-Za-z0-9_-]+$/);

    await registerFromInvite(friendPageA, inviteUrl, friendA, gameName, gameId!);
    await saveWishlist(friendPageA, gameId!, friendA);
    await registerFromInvite(friendPageB, inviteUrl, friendB, gameName, gameId!);
    await saveWishlist(friendPageB, gameId!, friendB);

    await friendPageA.goto(`/games/${gameId}/participants`);
    await expect(friendPageA.getByRole('heading', { name: 'Участники' })).toBeVisible();
    for (const person of people.slice(0, 3)) await expect(friendPageA.locator('.participant-list')).toContainText(fullName(person));
    await expect(friendPageA.getByRole('button', { name: 'Создать ссылку' })).toHaveCount(0);
    for (const person of people.slice(0, 3)) {
      await expect(friendPageA.locator('.participant-list')).not.toContainText(person.wants);
      await expect(friendPageA.locator('.participant-list')).not.toContainText(person.avoids);
    }
    expect((await fetchJson<{ participants: Array<Record<string, unknown>> }>(friendPageA, `/games/${gameId}/participants`)).participants.every((participant) =>
      Object.keys(participant).sort().join(',') === 'avatarUrl,firstName,id,lastName,ready')).toBe(true);

    await page.goto(`/games/${gameId}/participants`);
    await expect(page.getByText('3 из 3 готовы')).toBeVisible();
    for (const person of people.slice(0, 3)) await expect(page.locator('.participant-list')).toContainText(fullName(person));

    const initialRoster = await fetchJson<{ participants: Array<{ id: string; firstName: string; lastName: string }> }>(page, `/games/${gameId}/participants`);
    const creatorId = initialRoster.participants.find((participant) => participant.firstName === creator.firstName && participant.lastName === creator.lastName)?.id;
    const friendAId = initialRoster.participants.find((participant) => participant.firstName === friendA.firstName && participant.lastName === friendA.lastName)?.id;
    expect(creatorId).toBeTruthy();
    expect(friendAId).toBeTruthy();

    const excludedPair = page.locator('.pair-option').filter({ hasText: fullName(creator) }).filter({ hasText: fullName(friendA) });
    await excludedPair.locator('input[type="checkbox"]').check();
    await page.getByRole('button', { name: 'Сохранить исключения' }).click();
    await expect(page.getByRole('status').filter({ hasText: 'действуют в обе стороны' })).toBeVisible();
    const initialExclusions = await fetchJson<{ pairs: Array<{ participantAId: string; participantBId: string }> }>(page, `/games/${gameId}/exclusions`);
    const expectedPair = { participantAId: [creatorId!, friendAId!].sort()[0], participantBId: [creatorId!, friendAId!].sort()[1] };
    expect(initialExclusions.pairs).toEqual([expectedPair]);
    expect([creatorId!, friendAId!].every((id) => initialRoster.participants.some((participant) => participant.id === id))).toBe(true);

    const threePlayerDrawResponse = page.waitForResponse((response) =>
      response.request().method() === 'POST' && new URL(response.url()).pathname.endsWith('/draw'),
    );
    await page.getByRole('button', { name: 'Начать жеребьёвку' }).click();
    const threePlayerDraw = await threePlayerDrawResponse;
    const threePlayerBody = await threePlayerDraw.json() as { error?: { code?: string; message?: string } };
    expect(threePlayerDraw.status()).toBe(409);
    expect(threePlayerBody.error?.code).toBe('draw_impossible');
    await expect(page.getByRole('alert')).toContainText('С этими исключениями невозможно распределить всех участников');

    await registerFromInvite(friendPageC, inviteUrl, friendC, gameName, gameId!);
    await saveWishlist(friendPageC, gameId!, friendC);

    await page.goto(`/games/${gameId}/participants`);
    await expect(page.getByText('4 из 4 готовы')).toBeVisible();
    for (const person of people) await expect(page.locator('.participant-list')).toContainText(fullName(person));
    const roster = await fetchJson<{ participants: Array<{ id: string; firstName: string; lastName: string; ready: boolean }> }>(page, `/games/${gameId}/participants`);
    expect(roster.participants).toHaveLength(4);
    expect(roster.participants.every((participant) => participant.ready)).toBe(true);
    const gameSummary = await fetchJson<{ game: { id: string; state: string }; memberCount: number; myReady: boolean; myWishlistConfirmed: boolean; isCreator: boolean }>(page, `/games/${gameId}`);
    expect(gameSummary).toMatchObject({ game: { id: gameId, state: 'preparing' }, memberCount: 4, myReady: true, myWishlistConfirmed: true, isCreator: true });
    const creatorRosterId = roster.participants.find((participant) => participant.firstName === creator.firstName && participant.lastName === creator.lastName)?.id;
    const friendARosterId = roster.participants.find((participant) => participant.firstName === friendA.firstName && participant.lastName === friendA.lastName)?.id;
    expect(creatorRosterId).toBe(creatorId);
    expect(friendARosterId).toBe(friendAId);

    const exclusions = await fetchJson<{ pairs: Array<{ participantAId: string; participantBId: string }> }>(page, `/games/${gameId}/exclusions`);
    expect(exclusions.pairs).toEqual([expectedPair]);
    expect(exclusions.pairs.flatMap((pair) => [pair.participantAId, pair.participantBId]).every((id) => roster.participants.some((participant) => participant.id === id))).toBe(true);

    const drawAttempt = async () => {
      const responsePromise = page.waitForResponse((response) =>
        response.request().method() === 'POST' && new URL(response.url()).pathname.endsWith('/draw'),
      );
      await page.getByRole('button', { name: 'Начать жеребьёвку' }).click();
      const response = await responsePromise;
      const body = await response.json().catch(() => null);
      return { status: response.status(), body };
    };
    const drawAttempts = [await drawAttempt()];
    if (drawAttempts[0].status !== 200) {
      await expect(page.getByRole('button', { name: 'Начать жеребьёвку' })).toBeEnabled();
      drawAttempts.push(await drawAttempt());
    }
    const diagnostics = {
      gameId,
      roster: roster.participants,
      readinessCount: roster.participants.filter((participant) => participant.ready).length,
      exclusionPairs: exclusions.pairs,
      expectedExcludedRosterIds: [creatorId, friendAId],
      attempts: drawAttempts,
    };
    await test.info().attach('draw-diagnostics.json', { body: JSON.stringify(diagnostics, null, 2), contentType: 'application/json' });
    expect(drawAttempts.at(-1)?.status, `Draw response diagnostics: ${JSON.stringify(diagnostics)}`).toBe(200);
    await expect(page.getByRole('heading', { name: 'Жеребьёвка завершена' })).toBeVisible();
    await expect(page.getByRole('heading', { name: gameName, level: 1 })).toBeVisible();

    await friendPageC.goto(`/games/${gameId}/participants`);
    await expect(friendPageC.getByRole('heading', { name: 'Участники' })).toBeVisible();
    for (const person of people) {
      await expect(friendPageC.locator('.participant-list')).toContainText(fullName(person));
      await expect(friendPageC.locator('.participant-list')).not.toContainText(person.wants);
      await expect(friendPageC.locator('.participant-list')).not.toContainText(person.avoids);
    }
    await expect(friendPageC.getByRole('button', { name: 'Начать жеребьёвку' })).toHaveCount(0);
    const postDrawRoster = await fetchJson<{ participants: Array<Record<string, unknown>> }>(friendPageC, `/games/${gameId}/participants`);
    expect(postDrawRoster.participants.every((participant) => Object.keys(participant).sort().join(',') === 'avatarUrl,firstName,id,lastName,ready')).toBe(true);

    const assignments: Array<{ giver: Participant; recipientName: string; wants: string; avoids: string }> = [];
    for (const [participantPage, giver] of [[page, creator], [friendPageA, friendA], [friendPageB, friendB], [friendPageC, friendC]] as const) {
      await participantPage.goto(`/games/${gameId}/assignment`);
      await expect(participantPage.getByRole('heading', { name: 'Вы дарите подарок' })).toBeVisible();
      const responseData = await fetchJson<{ recipient: { id: string; firstName: string; lastName: string }; wishlist: { wants: string; avoids: string } }>(participantPage, `/games/${gameId}/assignment/me`);
      const recipientName = `${responseData.recipient.firstName} ${responseData.recipient.lastName}`;
      expect(recipientName).not.toBe(fullName(giver));
      await expect(participantPage.locator('.recipient-profile h2')).toHaveText(recipientName);
      await expect(participantPage.locator('.wishlist-detail')).toContainText(responseData.wishlist.wants);
      await expect(participantPage.locator('.wishlist-detail')).toContainText(responseData.wishlist.avoids);
      expect(Object.keys(responseData).sort()).toEqual(['recipient', 'wishlist']);
      assignments.push({ giver, recipientName, wants: responseData.wishlist.wants, avoids: responseData.wishlist.avoids });
    }

    const names = people.map(fullName);
    expect(assignments.map((assignment) => assignment.recipientName).sort()).toEqual([...names].sort());
    expect(assignments.some((assignment) => fullName(assignment.giver) === fullName(creator) && assignment.recipientName === fullName(friendA))).toBe(false);
    expect(assignments.some((assignment) => fullName(assignment.giver) === fullName(friendA) && assignment.recipientName === fullName(creator))).toBe(false);

    await expect.poll(async () => {
      const messages = await listMail(mailpit);
      return people.filter((person) => messages.some((message) => mailRecipients(message).includes(person.email) && mailSubject(message).includes('Добро пожаловать'))).length;
    }, { timeout: 45_000, intervals: [500, 1_000, 2_000], message: 'четыре welcome-письма в Mailpit' }).toBe(4);

    for (const person of people) {
      const welcome = await waitForMail(mailpit, (message) => mailRecipients(message).includes(person.email) && mailSubject(message).includes('Добро пожаловать'));
      const body = await detailsOf(await getMail(mailpit, welcome));
      expect(body).toContain('Аккаунт создан');
    }

    for (const assignment of assignments) {
      const drawMail = await waitForMail(mailpit, (message) => mailRecipients(message).includes(assignment.giver.email) && mailSubject(message).includes(gameName));
      const body = await detailsOf(await getMail(mailpit, drawMail));
      expect(body).toContain(assignment.recipientName);
      expect(body).toContain(assignment.wants);
      expect(body).toContain(assignment.avoids);
      for (const other of assignments.filter((candidate) => candidate.giver.email !== assignment.giver.email)) {
        expect(body).not.toContain(other.recipientName);
        expect(body).not.toContain(other.wants);
        expect(body).not.toContain(other.avoids);
      }
    }

    await friendPageB.goto('/forgot-password');
    await friendPageB.getByLabel('Электронная почта').fill(friendB.email);
    await friendPageB.getByRole('button', { name: 'Отправить ссылку' }).click();
    await expect(friendPageB.getByRole('status').filter({ hasText: 'письмо уже отправлено' })).toBeVisible();
    const resetMail = await waitForMail(mailpit, (message) => mailRecipients(message).includes(friendB.email) && mailSubject(message).includes('Сброс пароля'));
    const resetBody = await detailsOf(await getMail(mailpit, resetMail));
    const resetLink = resetBody.match(/http:\/\/localhost:13000\/reset-password\?token=[A-Za-z0-9_-]+/)?.[0];
    expect(resetLink, 'password reset link in email').toBeTruthy();

    await friendPageB.goto(resetLink!);
    await expect(friendPageB).toHaveURL(/\/reset-password$/);
    await friendPageB.getByLabel('Новый пароль').fill('NewWinterGift!2026');
    await friendPageB.getByRole('button', { name: 'Сохранить новый пароль' }).click();
    await expect(friendPageB.getByRole('status').filter({ hasText: 'Пароль изменён' })).toBeVisible();

    const freshPage = await contextB.newPage();
    await freshPage.goto('/login');
    await freshPage.getByLabel('Электронная почта').fill(friendB.email);
    await freshPage.getByLabel('Пароль').fill('NewWinterGift!2026');
    await freshPage.getByRole('button', { name: 'Войти' }).click();
    await expect(freshPage.getByRole('heading', { name: `Привет, ${friendB.firstName}!` })).toBeVisible();
  } finally {
    await contextA.close();
    await contextB.close();
    await contextC.close();
  }
});
