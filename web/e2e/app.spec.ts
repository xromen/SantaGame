import { expect, test, type Page } from '@playwright/test';

type MockUser = {
  id: string;
  email: string;
  role: 'user' | 'admin';
  hasPassword: boolean;
  firstName: string | null;
  lastName: string | null;
  gender: 'male' | 'female' | 'unspecified' | null;
  birthDate: string | null;
  avatarUrl: string;
  profileComplete: boolean;
};

type MockGame = { id: string; name: string; state: 'preparing' | 'drawn' };
type Pair = { participantAId: string; participantBId: string };
type ApiCall = { path: string; method: string; body?: Record<string, unknown>; multipart: boolean; headers: Record<string, string> };
type Reply = { status?: number; body?: unknown };

const user: MockUser = {
  id: 'user-1', email: 'anya@example.com', role: 'user', hasPassword: true,
  firstName: 'Аня', lastName: 'Снегова', gender: 'female', birthDate: '1994-02-10',
  avatarUrl: '/avatars/female-01.png', profileComplete: true,
};

const game: MockGame = { id: 'game-1', name: 'Игра друзей', state: 'preparing' };

const participants = [
  { id: 'member-a', firstName: 'Аня', lastName: 'Снегова', avatarUrl: '/avatars/female-01.png', ready: true },
  { id: 'member-b', firstName: 'Миша', lastName: 'Снегов', avatarUrl: '/avatars/male-01.png', ready: true },
  { id: 'member-c', firstName: 'Лиза', lastName: 'Морозова', avatarUrl: '/avatars/female-02.png', ready: true },
];

type MockState = {
  user?: MockUser | null;
  isCreator?: boolean;
  game?: MockGame;
  games?: MockGame[];
  participants?: typeof participants;
  exclusions?: Pair[];
  wishlist?: { wants: string; avoids: string; confirmed: boolean };
  assignment?: unknown;
  drawImpossible?: boolean;
  inviteActive?: boolean;
  photoUploadFailures?: number;
  adminUsers?: Array<MockUser & { createdAt: string }>;
  adminUserDetails?: Record<string, { user: MockUser & { authMethods?: ('email' | 'google' | 'yandex')[] }; adminCount: number; games: Array<{ game: MockGame; wishlist: { wants: string; avoids: string; confirmed: boolean }; recipient: { id: string; firstName: string; lastName: string } | null }> }>;
  adminGames?: Array<{ id: string; name: string; state: 'preparing' | 'drawn'; creator: { id: string; name: string }; memberCount: number; createdAt: string }>;
  adminGameDetails?: Record<string, { game: MockGame; creatorId: string; participants: Array<{ id: string; email: string; firstName: string; lastName: string; avatarUrl: string; isCreator: boolean; ready: boolean; canRemove: boolean }> }>;
  resetTokenUsed?: boolean;
};

async function installApi(page: Page, initial: MockState = {}) {
  const state = {
    user: initial.user ?? null,
    isCreator: initial.isCreator ?? false,
    game: initial.game ?? { ...game },
    games: initial.games ?? [],
    participants: initial.participants ?? participants,
    exclusions: initial.exclusions ?? [] as Pair[],
    wishlist: initial.wishlist ?? { wants: '', avoids: '', confirmed: Boolean(initial.user) },
    assignment: initial.assignment ?? {
      recipient: { id: 'member-b', firstName: 'Миша', lastName: 'Снегов', avatarUrl: '/avatars/male-01.png' },
      wishlist: { wants: 'Настольная игра', avoids: 'Сладости' },
    },
    drawImpossible: initial.drawImpossible ?? false,
    inviteActive: initial.inviteActive ?? false,
    photoUploadFailures: initial.photoUploadFailures ?? 0,
    adminUsers: initial.adminUsers ?? [],
    adminUserDetails: initial.adminUserDetails ?? {},
    adminGames: initial.adminGames ?? [],
    adminGameDetails: initial.adminGameDetails ?? {},
    resetTokenUsed: initial.resetTokenUsed ?? false,
  };
  const calls: ApiCall[] = [];

  await page.route('**/api/**', async (route) => {
    const request = route.request();
    const path = new URL(request.url()).pathname;
    const method = request.method();
    const contentType = request.headers()['content-type'] || '';
    let body: Record<string, unknown> | undefined;
    if (contentType.includes('application/json') && request.postData()) {
      body = JSON.parse(request.postData()!) as Record<string, unknown>;
    }
    const multipart = contentType.includes('multipart/form-data');
    calls.push({ path, method, body, multipart, headers: request.headers() });

    const reply = (status: number, payload?: unknown): Reply => ({ status, body: payload });
    const gameDetails = () => ({
      game: { ...state.game },
      memberCount: state.participants.length,
      myReady: state.wishlist.confirmed && state.user?.profileComplete === true,
      myWishlistConfirmed: state.wishlist.confirmed,
      isCreator: state.isCreator,
      hasActiveInvite: state.inviteActive,
    });
    let response: Reply = reply(404, { error: { code: 'not_found', message: 'Not found' } });

    if (method === 'GET' && path === '/api/auth/session') {
      response = reply(200, state.user ? { user: state.user, csrfToken: 'csrf-test-token' } : { user: null });
    } else if ((method === 'POST' && (path === '/api/auth/register' || path === '/api/auth/login'))) {
      const avatarId = String(body?.avatarId || (body?.gender === 'female' ? 'female-01' : 'male-01'));
      state.user = { ...user, email: String(body?.email || user.email), avatarUrl: `/avatars/${avatarId}.png` };
      response = reply(path.endsWith('/register') ? 201 : 200, { user: state.user, csrfToken: 'csrf-test-token' });
    } else if (method === 'POST' && path === '/api/auth/logout') {
      state.user = null;
      response = reply(204);
    } else if (method === 'POST' && path === '/api/auth/password') {
      if (state.user) state.user = { ...state.user, hasPassword: true };
      response = reply(204);
    } else if (method === 'GET' && path === '/api/admin/users') {
      response = reply(200, { users: state.adminUsers });
    } else if (method === 'GET' && /^\/api\/admin\/users\/[^/]+$/.test(path)) {
      const id = path.split('/').pop()!;
      response = state.adminUserDetails[id] ? reply(200, state.adminUserDetails[id]) : reply(404, { error: { code: 'not_found', message: 'Not found' } });
    } else if (method === 'PATCH' && /^\/api\/admin\/users\/[^/]+$/.test(path)) {
      const id = path.split('/').pop()!;
      const details = state.adminUserDetails[id];
      if (details) {
        details.user = { ...details.user, ...body };
        response = reply(200, { user: details.user });
      }
    } else if (method === 'PUT' && /^\/api\/admin\/users\/[^/]+\/role$/.test(path)) {
      const id = path.split('/')[4];
      const role = String(body?.role);
      const details = state.adminUserDetails[id];
      if (details && (role === 'admin' || role === 'user')) {
        details.user = { ...details.user, role };
        details.adminCount += role === 'admin' ? 1 : -1;
        response = reply(200, { id, role });
      }
    } else if (method === 'POST' && /^\/api\/admin\/users\/[^/]+\/password\/reset$/.test(path)) {
      state.resetTokenUsed = false;
      response = reply(200, { token: 'one-time-reset-token' });
    } else if (method === 'POST' && path === '/api/auth/password/reset') {
      if (state.resetTokenUsed) {
        response = reply(400, { error: { code: 'invalid_token', message: 'Reset token already used' } });
      } else {
        state.resetTokenUsed = true;
        response = reply(204);
      }
    } else if (method === 'GET' && path === '/api/admin/games') {
      response = reply(200, { games: state.adminGames });
    } else if (method === 'GET' && /^\/api\/admin\/games\/[^/]+$/.test(path)) {
      const id = path.split('/').pop()!;
      response = state.adminGameDetails[id] ? reply(200, state.adminGameDetails[id]) : reply(404, { error: { code: 'not_found', message: 'Not found' } });
    } else if (method === 'DELETE' && /^\/api\/admin\/games\/[^/]+\/participants\/[^/]+$/.test(path)) {
      const parts = path.split('/');
      const details = state.adminGameDetails[parts[4]];
      if (details) {
        details.participants = details.participants.filter((participant) => participant.id !== parts[6]);
        response = reply(204);
      }
    } else if (method === 'GET' && path === '/api/games') {
      response = reply(200, { games: state.games.map((item) => ({ ...item, memberCount: state.participants.length, myReady: state.wishlist.confirmed && state.user?.profileComplete === true, isCreator: state.isCreator })) });
    } else if (method === 'POST' && path === '/api/games') {
      state.game = { ...game, name: String(body?.name || game.name) };
      state.isCreator = true;
      state.wishlist = { wants: '', avoids: '', confirmed: false };
      response = reply(201, { game: state.game });
    } else if (method === 'GET' && /^\/api\/games\/[^/]+$/.test(path)) {
      response = reply(200, gameDetails());
    } else if (method === 'GET' && path === `/api/games/${state.game.id}/participants`) {
      response = reply(200, { participants: state.participants.map((person) => ({ ...person, isMe: person.id === 'member-a' })) });
    } else if (method === 'DELETE' && path.startsWith(`/api/games/${state.game.id}/participants/`)) {
      state.participants = state.participants.filter((person) => path.endsWith('/me') ? person.id !== 'member-a' : person.id !== path.split('/').pop());
      response = reply(204);
    } else if (method === 'GET' && path === `/api/games/${state.game.id}/exclusions`) {
      response = reply(200, { pairs: state.exclusions });
    } else if (method === 'PUT' && path === `/api/games/${state.game.id}/exclusions`) {
      state.exclusions = Array.isArray(body?.pairs) ? body.pairs as Pair[] : [];
      response = reply(204);
    } else if (method === 'POST' && path === `/api/games/${state.game.id}/invites`) {
      state.inviteActive = true;
      response = reply(201, { inviteId: 'invite-1', url: 'http://127.0.0.1:5173/invite/invite-secret' });
    } else if (method === 'DELETE' && path === `/api/games/${state.game.id}/invites/active`) {
      state.inviteActive = false;
      response = reply(204);
    } else if (method === 'GET' && /^\/api\/invites\/[^/]+$/.test(path)) {
      response = reply(200, { game: { id: state.game.id, name: state.game.name }, status: 'active' });
    } else if (method === 'POST' && /^\/api\/invites\/[^/]+\/accept$/.test(path)) {
      state.wishlist = { wants: '', avoids: '', confirmed: false };
      response = reply(200, { game: state.game });
    } else if (method === 'GET' && path === `/api/games/${state.game.id}/wishlist/me`) {
      response = reply(200, state.wishlist);
    } else if (method === 'PUT' && path === `/api/games/${state.game.id}/wishlist/me`) {
      state.wishlist = {
        wants: String(body?.wants || ''),
        avoids: String(body?.avoids || ''),
        confirmed: body?.confirmed === true,
      };
      response = reply(200, state.wishlist);
    } else if (method === 'POST' && path === `/api/games/${state.game.id}/draw`) {
      if (state.drawImpossible) {
        response = reply(409, { error: { code: 'draw_impossible', message: 'No full assignment' } });
      } else {
        state.game = { ...state.game, state: 'drawn' };
        response = reply(200, { game: state.game });
      }
    } else if (method === 'GET' && path === `/api/games/${state.game.id}/assignment/me`) {
      response = reply(200, state.assignment);
    } else if (method === 'GET' && path === '/api/profile') {
      response = reply(200, { user: state.user || user });
    } else if (method === 'PATCH' && path === '/api/profile') {
      if (state.user) {
        state.user = {
          ...state.user,
          firstName: String(body?.firstName || ''),
          lastName: String(body?.lastName || ''),
          gender: (body?.gender || 'unspecified') as MockUser['gender'],
          birthDate: String(body?.birthDate || ''),
          profileComplete: true,
        };
      }
      response = reply(200, { user: state.user });
    } else if (method === 'PUT' && path === '/api/profile/avatar/preset') {
      if (state.user) state.user = { ...state.user, avatarUrl: `/avatars/${String(body?.avatarId)}.png` };
      response = reply(200, { user: state.user });
    } else if (method === 'POST' && path === '/api/profile/avatar') {
      if (state.photoUploadFailures > 0) {
        state.photoUploadFailures -= 1;
        response = reply(500, { error: { code: 'internal_error', message: 'Не удалось сохранить фото' } });
      } else {
        if (state.user) state.user = { ...state.user, avatarUrl: '/api/avatars/upload-1' };
        response = reply(201, { user: state.user });
      }
    }

    if (response.status === 204) {
      await route.fulfill({ status: 204 });
    } else {
      await route.fulfill({
        status: response.status || 200,
        contentType: 'application/json',
        body: JSON.stringify(response.body),
      });
    }
  });

  return { state, calls };
}

test('регистрация создаёт аккаунт и открывает список игр', async ({ page }) => {
  const { calls } = await installApi(page);
  await page.goto('/register');

  await page.getByLabel('Имя').fill('Аня');
  await page.getByLabel('Фамилия').fill('Снегова');
  await page.getByLabel('Пол').selectOption('female');
  await page.getByLabel('Дата рождения').fill('1994-02-10');
  await page.getByLabel('Электронная почта').fill('anya@example.com');
  await page.getByLabel('Пароль').fill('WinterGift!2026');
  await page.locator('.avatar-picker label').filter({ hasText: 'Женский 02' }).click();
  await page.getByRole('button', { name: 'Создать аккаунт' }).click();

  await expect(page.getByRole('heading', { name: 'Привет, Аня!' })).toBeVisible();
  await expect(page.getByText('Пока нет игр')).toBeVisible();
  const registration = calls.find((call) => call.path === '/api/auth/register');
  expect(registration?.body).toMatchObject({ firstName: 'Аня', lastName: 'Снегова', gender: 'female', birthDate: '1994-02-10', avatarId: 'female-02' });
  expect(registration?.multipart).toBe(false);
});

test('регистрация загружает своё фото, а после временной ошибки позволяет повторить', async ({ page }) => {
  const { calls } = await installApi(page, { photoUploadFailures: 1 });
  await page.goto('/register');

  await page.getByLabel('Имя').fill('Аня');
  await page.getByLabel('Фамилия').fill('Снегова');
  await page.getByLabel('Пол').selectOption('female');
  await page.getByLabel('Дата рождения').fill('1994-02-10');
  await page.getByLabel('Электронная почта').fill('anya@example.com');
  await page.getByLabel('Пароль').fill('WinterGift!2026');
  await page.locator('#register-photo').setInputFiles({
    name: 'avatar.png',
    mimeType: 'image/png',
    buffer: Buffer.from('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+/Yf8AAAAASUVORK5CYII=', 'base64'),
  });
  await page.getByRole('button', { name: 'Создать аккаунт' }).click();

  await expect(page.getByText(/Аккаунт уже создан, но фото профиля не загрузилось/)).toBeVisible();
  await expect(page.getByRole('button', { name: 'Продолжить без фото' })).toBeVisible();
  const registration = calls.find((call) => call.path === '/api/auth/register');
  expect(registration?.body).not.toHaveProperty('avatarId');
  expect(calls.filter((call) => call.path === '/api/profile/avatar' && call.method === 'POST')).toHaveLength(1);
  await page.getByRole('button', { name: 'Повторить загрузку' }).click();

  await expect(page.getByRole('heading', { name: 'Привет, Аня!' })).toBeVisible();
  expect(calls.filter((call) => call.path === '/api/auth/register')).toHaveLength(1);
  const uploads = calls.filter((call) => call.path === '/api/profile/avatar' && call.method === 'POST');
  expect(uploads).toHaveLength(2);
  expect(uploads.every((call) => call.multipart && call.headers['x-csrf-token'] === 'csrf-test-token')).toBe(true);
});

test('после ошибки загрузки регистрации можно продолжить с preset-аватаром', async ({ page }) => {
  const { calls } = await installApi(page, { photoUploadFailures: 2 });
  await page.goto('/register');
  await page.getByLabel('Имя').fill('Аня');
  await page.getByLabel('Фамилия').fill('Снегова');
  await page.getByLabel('Пол').selectOption('female');
  await page.getByLabel('Дата рождения').fill('1994-02-10');
  await page.getByLabel('Электронная почта').fill('anya@example.com');
  await page.getByLabel('Пароль').fill('WinterGift!2026');
  await page.locator('#register-photo').setInputFiles({
    name: 'avatar.png',
    mimeType: 'image/png',
    buffer: Buffer.from('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+/Yf8AAAAASUVORK5CYII=', 'base64'),
  });
  await page.getByRole('button', { name: 'Создать аккаунт' }).click();
  await expect(page.getByText(/Аккаунт уже создан, но фото профиля не загрузилось/)).toBeVisible();
  await page.getByRole('button', { name: 'Продолжить без фото' }).click();

  await expect(page.getByRole('heading', { name: 'Привет, Аня!' })).toBeVisible();
  expect(calls.filter((call) => call.path === '/api/auth/register')).toHaveLength(1);
  expect(calls.filter((call) => call.path === '/api/profile/avatar' && call.method === 'POST')).toHaveLength(1);
});

test('регистрация принимает шесть Unicode code points, а пять не отправляет', async ({ page }) => {
  const { calls } = await installApi(page);
  await page.goto('/register');
  await page.getByLabel('Имя').fill('Аня');
  await page.getByLabel('Фамилия').fill('Снегова');
  await page.getByLabel('Пол').selectOption('female');
  await page.getByLabel('Дата рождения').fill('1994-02-10');
  await page.getByLabel('Электронная почта').fill('anya@example.com');
  await page.getByLabel('Пароль').fill('🎅'.repeat(5));
  await page.getByRole('button', { name: 'Создать аккаунт' }).click();
  await expect(page.getByText('Пароль должен содержать не менее 6 символов.')).toBeVisible();
  expect(calls.some((call) => call.path === '/api/auth/register')).toBe(false);
  await expect(page.getByText(/байт|до\s+\d+\s+символ/i)).toHaveCount(0);
  await expect(page.getByLabel('Пароль')).toHaveAttribute('minlength', '6');
  await expect(page.getByLabel('Пароль')).not.toHaveAttribute('maxlength', /.+/);

  await page.getByLabel('Пароль').fill('🎅'.repeat(6));
  await page.getByRole('button', { name: 'Создать аккаунт' }).click();
  await expect(page.getByRole('heading', { name: 'Привет, Аня!' })).toBeVisible();
  expect(calls.find((call) => call.path === '/api/auth/register')?.body?.password).toBe('🎅'.repeat(6));
});

test('OAuth-кнопки сохраняют безопасный returnTo', async ({ page }) => {
  await installApi(page);
  await page.goto('/login?returnTo=%2Fgames%2Fgame-1');

  await expect(page.getByRole('link', { name: 'Google' })).toHaveAttribute('href', '/api/auth/oauth/google/start?returnTo=%2Fgames%2Fgame-1');
  await expect(page.getByRole('link', { name: 'Яндекс' })).toHaveAttribute('href', '/api/auth/oauth/yandex/start?returnTo=%2Fgames%2Fgame-1');
});

test('инвайт просит подтверждение, затем login вступает и открывает обязательный wishlist', async ({ page }) => {
  const { calls } = await installApi(page, { game: { ...game, name: 'Подарки для друзей' } });
  await page.goto('/invite/invite-secret');

  await expect(page.getByRole('heading', { name: '«Подарки для друзей»' })).toBeVisible();
  await expect(page).not.toHaveURL(/invite-secret/);
  await expect(page.getByRole('button', { name: 'Да, присоединиться' })).toBeVisible();
  expect(calls.some((call) => call.path.endsWith('/accept'))).toBe(false);
  await page.getByRole('button', { name: 'Да, присоединиться' }).click();
  await expect(page.getByRole('link', { name: 'Войти' })).toBeVisible();
  expect(calls.some((call) => call.path.endsWith('/accept'))).toBe(false);
  await expect(page.getByRole('link', { name: 'Google' })).toHaveAttribute('href', '/api/auth/oauth/google/start?returnTo=%2Finvite');
  await page.reload();
  await expect(page.getByRole('heading', { name: 'Войдите, чтобы продолжить' })).toBeVisible();
  await page.getByRole('link', { name: 'Войти' }).click();
  await page.getByLabel('Электронная почта').fill('anya@example.com');
  await page.getByLabel('Пароль').fill('WinterGift!2026');
  await page.getByRole('button', { name: 'Войти' }).click();

  await expect(page.getByRole('heading', { name: 'Что подарить?' })).toBeVisible();
  await expect(page).toHaveURL(/\/games\/game-1\/wishlist$/);
  await expect(page).not.toHaveURL(/invite-secret/);
  const accept = calls.find((call) => call.path === '/api/invites/invite-secret/accept');
  expect(accept?.headers['x-csrf-token']).toBe('csrf-test-token');
  expect(calls.filter((call) => call.path.endsWith('/accept'))).toHaveLength(1);
});

test('отказ от инвайта не вступает в игру', async ({ page }) => {
  const { calls } = await installApi(page);
  await page.goto('/invite/invite-secret');
  await expect(page.getByRole('button', { name: 'Нет, не сейчас' })).toBeVisible();
  await page.getByRole('button', { name: 'Нет, не сейчас' }).click();

  await expect(page.getByRole('heading', { name: /Подарки уже ждут своего Санту/ })).toBeVisible();
  expect(calls.filter((call) => call.path.endsWith('/accept'))).toHaveLength(0);
});

test('авторизованный пользователь не из игры подтверждает приглашение перед вступлением', async ({ page }) => {
  const { calls } = await installApi(page, { user });
  await page.goto('/invite/invite-secret');
  await expect(page.getByRole('button', { name: 'Да, присоединиться' })).toBeVisible();
  expect(calls.filter((call) => call.path.endsWith('/accept'))).toHaveLength(0);

  await page.getByRole('button', { name: 'Да, присоединиться' }).click();
  await expect(page.getByRole('heading', { name: 'Что подарить?' })).toBeVisible();
  await expect(page).toHaveURL(/\/games\/game-1\/wishlist$/);
  expect(calls.filter((call) => call.path.endsWith('/accept'))).toHaveLength(1);
});

test('участник игры по приглашению сразу открывает страницу игры', async ({ page }) => {
  const { calls } = await installApi(page, { user, games: [game] });
  await page.goto('/invite/invite-secret');

  await expect(page).toHaveURL(/\/games\/game-1$/);
  await expect(page.getByRole('heading', { name: 'Игра друзей' })).toBeVisible();
  await expect(page.getByRole('button', { name: 'Да, присоединиться' })).toHaveCount(0);
  expect(calls.filter((call) => call.path.endsWith('/accept'))).toHaveLength(0);
});

test('регистрация по подтверждённому приглашению вступает и открывает wishlist', async ({ page }) => {
  const { calls } = await installApi(page);
  await page.goto('/invite/invite-secret');
  await page.getByRole('button', { name: 'Да, присоединиться' }).click();
  await page.getByRole('link', { name: 'Создать аккаунт' }).click();
  await page.getByLabel('Имя').fill('Аня');
  await page.getByLabel('Фамилия').fill('Снегова');
  await page.getByLabel('Пол').selectOption('female');
  await page.getByLabel('Дата рождения').fill('1994-02-10');
  await page.getByLabel('Электронная почта').fill('anya@example.com');
  await page.getByLabel('Пароль').fill('WinterGift!2026');
  await page.getByRole('button', { name: 'Создать аккаунт' }).click();

  await expect(page.getByRole('heading', { name: 'Что подарить?' })).toBeVisible();
  await expect(page).toHaveURL(/\/games\/game-1\/wishlist$/);
  expect(calls.filter((call) => call.path === '/api/invites/invite-secret/accept' && call.method === 'POST')).toHaveLength(1);
  expect(calls.some((call) => call.path.endsWith('/participants'))).toBe(false);
});

test('создатель создаёт игру и становится её первым участником', async ({ page }) => {
  const { calls } = await installApi(page, { user });
  await page.goto('/create-game');
  await page.getByLabel('Название игры').fill('Тайный обмен 2026');
  await page.getByRole('button', { name: 'Создать игру' }).click();

  await expect(page.getByRole('heading', { name: 'Тайный обмен 2026', level: 1 })).toBeVisible();
  const create = calls.find((call) => call.path === '/api/games' && call.method === 'POST');
  expect(create?.body).toEqual({ name: 'Тайный обмен 2026' });
  expect(create?.headers['x-csrf-token']).toBe('csrf-test-token');
});

test('игрок сохраняет оба поля вишлиста', async ({ page }) => {
  const { calls } = await installApi(page, { user, wishlist: { wants: '', avoids: '', confirmed: false } });
  await page.goto('/games/game-1/wishlist');

  await page.getByLabel('Что вы хотите получить').fill('Настольную игру');
  await page.getByLabel('Что точно не хочется получить').fill('Сладости');
  await page.getByRole('button', { name: 'Сохранить вишлист' }).click();

  await expect(page).toHaveURL(/\/games\/game-1$/);
  await expect(page.getByText('Вы готовы к жеребьёвке')).toBeVisible();
  const save = calls.find((call) => call.path.endsWith('/wishlist/me') && call.method === 'PUT');
  expect(save?.body).toEqual({ wants: 'Настольную игру', avoids: 'Сладости', confirmed: true });
  expect(save?.headers['x-csrf-token']).toBe('csrf-test-token');
});

test('вход по прямому URL сначала требует сохранить wishlist, пустой список — подтвердить', async ({ page }) => {
  const { calls, state } = await installApi(page, { user, wishlist: { wants: '', avoids: '', confirmed: false } });
  await page.goto('/games/game-1/participants');
  await expect(page).toHaveURL(/\/games\/game-1\/wishlist$/);
  await expect(page.getByRole('heading', { name: 'Что подарить?' })).toBeVisible();
  expect(calls.some((call) => call.path.endsWith('/participants'))).toBe(false);
  await page.goto('/games/game-1');
  await expect(page).toHaveURL(/\/games\/game-1\/wishlist$/);

  const save = page.getByRole('button', { name: 'Сохранить вишлист' });
  await expect(save).toBeDisabled();
  await page.getByLabel(/У меня нет пожеланий/).check();
  await expect(save).toBeEnabled();
  await save.click();

  const saveCall = calls.find((call) => call.path.endsWith('/wishlist/me') && call.method === 'PUT');
  expect(saveCall?.body).toEqual({ wants: '', avoids: '', confirmed: true });
  expect(state.wishlist.confirmed).toBe(true);
  await expect(page).toHaveURL(/\/games\/game-1$/);
});

test('создатель сохраняет взаимную пару, управляет ссылкой и видит невозможность жеребьёвки', async ({ page }) => {
  const { calls, state } = await installApi(page, { user, isCreator: true, drawImpossible: true });
  await page.goto('/games/game-1/participants');
  await expect(page.getByText('3 из 3 готовы')).toBeVisible();

  await page.getByRole('button', { name: 'Добавить исключение' }).click();
  const firstPicker = page.getByText('Выберите участника').nth(0);
  await firstPicker.click();
  const firstOptions = page.getByRole('listbox', { name: 'Первый участник, исключение 1' });
  await expect(firstOptions).toBeVisible();
  const triggerBox = await page.locator('.participant-picker-trigger').nth(0).boundingBox();
  const arrowBox = await page.locator('.participant-picker-chevron').nth(0).boundingBox();
  expect(triggerBox && arrowBox && arrowBox.x + arrowBox.width).toBeGreaterThan(triggerBox!.x + triggerBox!.width - 35);
  await expect(firstOptions.getByRole('option', { name: /Аня Снегова/ }).locator('img')).toHaveAttribute('src', '/avatars/female-01.png');
  await firstOptions.getByRole('option', { name: /Аня Снегова/ }).focus();
  await expect(firstOptions).toBeVisible();
  await page.keyboard.press('Enter');
  await expect(page.locator('.participant-picker-trigger').nth(0).locator('img')).toHaveAttribute('src', '/avatars/female-01.png');
  await page.getByText('Выберите участника').click();
  const secondOptions = page.getByRole('listbox', { name: 'Второй участник, исключение 1' });
  await page.getByRole('button', { name: 'Добавить исключение' }).focus();
  await expect(secondOptions).toBeHidden();
  await page.locator('.participant-picker-trigger').nth(1).click();
  const reopenedSecondOptions = page.getByRole('listbox', { name: 'Второй участник, исключение 1' });
  await expect(reopenedSecondOptions).toBeVisible();
  await expect(reopenedSecondOptions.getByRole('option', { name: /Аня Снегова/ })).toBeDisabled();
  await expect(reopenedSecondOptions.getByRole('option', { name: /Миша Снегов/ }).locator('img')).toHaveAttribute('src', '/avatars/male-01.png');
  await reopenedSecondOptions.getByRole('option', { name: /Миша Снегов/ }).click();
  await page.getByRole('button', { name: 'Сохранить исключения' }).click();
  const exclusionSave = calls.find((call) => call.path.endsWith('/exclusions') && call.method === 'PUT');
  expect(exclusionSave?.body?.pairs).toEqual([{ participantAId: 'member-a', participantBId: 'member-b' }]);
  await expect(page.getByText('действуют в обе стороны')).toBeVisible();

  await page.getByRole('button', { name: 'Создать ссылку' }).click();
  await expect(page.getByLabel('Ссылка-приглашение')).toHaveValue('http://127.0.0.1:5173/invite/invite-secret');
  await page.getByRole('button', { name: 'Отозвать ссылку' }).click();
  expect(state.inviteActive).toBe(false);

  await page.getByRole('button', { name: 'Начать жеребьёвку' }).click();
  await expect(page.getByText('С этими исключениями невозможно распределить всех участников. Измените пары и попробуйте снова.')).toBeVisible();
});

test('мобильный выбор участников показывает имена без фотографий и не переполняет экран', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await installApi(page, { user, isCreator: true });
  await page.goto('/games/game-1/participants');
  await page.getByRole('button', { name: 'Добавить исключение' }).click();
  const trigger = page.locator('.participant-picker-trigger').first();
  await trigger.click();
  await expect(trigger).toContainText('Выберите участника');
  await expect(trigger.locator('img')).toBeHidden();
  const options = page.getByRole('listbox', { name: 'Первый участник, исключение 1' });
  await expect(options.getByRole('option', { name: /Аня Снегова/ }).locator('img')).toBeHidden();
  await options.getByRole('option', { name: /Аня Снегова/ }).click();
  await expect(trigger).toContainText('Аня Снегова');
  const arrow = await page.locator('.participant-picker-chevron').first().boundingBox();
  const triggerBox = await trigger.boundingBox();
  expect(arrow && triggerBox && arrow.x + arrow.width).toBeGreaterThan(triggerBox!.x + triggerBox!.width - 35);
  expect(await page.locator('body').evaluate((el) => el.scrollWidth <= window.innerWidth)).toBe(true);
});

test('участник выходит из игры', async ({ page }) => {
  const { calls } = await installApi(page, { user, isCreator: false });
  page.on('dialog', (dialog) => dialog.accept());
  await page.goto('/games/game-1/participants');
  await page.getByRole('button', { name: 'Выйти из игры' }).click();
  expect(calls.some((call) => call.path.endsWith('/participants/me') && call.method === 'DELETE')).toBe(true);
  await expect(page).toHaveURL(/\/$/);
});

test('создатель может выгнать участника, но не себя', async ({ page }) => {
  const { calls } = await installApi(page, { user, isCreator: true });
  page.on('dialog', (dialog) => dialog.accept());
  await page.goto('/games/game-1/participants');
  await expect(page.locator('.participant-list li').first().getByRole('button', { name: 'Выгнать' })).toHaveCount(0);
  await page.locator('.participant-list li').nth(1).getByRole('button', { name: 'Выгнать' }).click();
  expect(calls.some((call) => call.path.endsWith('/participants/member-b') && call.method === 'DELETE')).toBe(true);
});

test('участник видит состав без пожеланий и без creator controls', async ({ page }) => {
  const { calls } = await installApi(page, { user, isCreator: false });
  await page.goto('/games/game-1/participants');

  await expect(page.getByRole('heading', { name: 'Участники' })).toBeVisible();
  for (const participant of participants) await expect(page.locator('.participant-list')).toContainText(`${participant.firstName} ${participant.lastName}`);
  await expect(page.locator('.participant-list')).not.toContainText('Настольная игра');
  await expect(page.locator('.participant-list')).not.toContainText('Сладости');
  await expect(page.getByRole('button', { name: 'Создать ссылку' })).toHaveCount(0);
  await expect(page.getByRole('button', { name: 'Сохранить исключения' })).toHaveCount(0);
  await expect(page.getByRole('button', { name: 'Начать жеребьёвку' })).toHaveCount(0);
  expect(calls.some((call) => call.path.endsWith('/participants'))).toBe(true);
  expect(calls.some((call) => call.path.endsWith('/exclusions'))).toBe(false);
});

test('после жеребьёвки участники по-прежнему видят состав, но не вишлисты', async ({ page }) => {
  const drawnGame = { ...game, state: 'drawn' as const };
  const { calls } = await installApi(page, { user, game: drawnGame, isCreator: false });
  await page.goto('/games/game-1/participants');

  await expect(page.getByRole('heading', { name: 'Участники' })).toBeVisible();
  for (const participant of participants) await expect(page.locator('.participant-list')).toContainText(`${participant.firstName} ${participant.lastName}`);
  await expect(page.locator('.participant-list')).not.toContainText('Настольная игра');
  await expect(page.getByRole('button', { name: 'Начать жеребьёвку' })).toHaveCount(0);
  await expect(page.getByRole('button', { name: 'Создать ссылку' })).toHaveCount(0);
  expect(calls.some((call) => call.path.endsWith('/participants'))).toBe(true);
  expect(calls.some((call) => call.path.endsWith('/exclusions'))).toBe(false);
});

test('создатель не может провести жеребьёвку с одним участником', async ({ page }) => {
  const { calls } = await installApi(page, { user, isCreator: true, participants: [participants[0]] });
  await page.goto('/games/game-1/participants');
  await expect(page.getByRole('button', { name: 'Начать жеребьёвку' })).toBeDisabled();
  expect(calls.some((call) => call.path.endsWith('/draw'))).toBe(false);
});

test('после жеребьёвки игрок видит только назначенного получателя и его пожелания', async ({ page }) => {
  const { calls } = await installApi(page, { user, isCreator: true });
  await page.goto('/games/game-1/participants');
  await page.getByRole('button', { name: 'Начать жеребьёвку' }).click();

  await expect(page.getByRole('heading', { name: 'Жеребьёвка завершена' })).toBeVisible();
  await page.getByRole('link', { name: 'Мой получатель' }).click();
  await expect(page.getByRole('heading', { name: 'Миша Снегов' })).toBeVisible();
  await expect(page.getByText('Настольная игра')).toBeVisible();
  await expect(page.getByText('Сладости')).toBeVisible();
  await expect(page.getByText('Лиза Морозова')).toHaveCount(0);
  await expect(page.locator('.participant-list')).toHaveCount(0);
  expect(calls.some((call) => call.path.endsWith('/assignment/me'))).toBe(true);
});

test('профиль редактируется, принимает аватар и позволяет задать пароль OAuth-пользователю', async ({ page }) => {
  const oauthUser = { ...user, hasPassword: false, firstName: null, lastName: null, gender: null, birthDate: null, profileComplete: false };
  const { calls } = await installApi(page, { user: oauthUser });
  await page.setViewportSize({ width: 375, height: 812 });
  await page.goto('/profile');
  await page.waitForResponse((response) => new URL(response.url()).pathname === '/api/profile' && response.request().method() === 'GET');
  await expect(page.getByText('Email: anya@example.com', { exact: true })).toBeVisible();
  await expect(page.getByLabel('Имя')).toHaveValue('');
  await expect(page.locator('.avatar-picker img')).toHaveCount(10);
  expect(await page.locator('.avatar-picker input[value^="male-"]').count()).toBe(5);
  expect(await page.locator('.avatar-picker input[value^="female-"]').count()).toBe(5);
  const profileSize = await page.evaluate(() => ({ viewport: window.innerWidth, document: document.documentElement.scrollWidth }));
  expect(profileSize.document).toBeLessThanOrEqual(profileSize.viewport);

  await page.getByLabel('Имя').fill('Оля');
  await page.getByLabel('Фамилия').fill('Зимина');
  await page.getByLabel('Пол').selectOption('female');
  await page.getByLabel('Дата рождения').fill('1992-12-01');
  await page.getByRole('button', { name: 'Сохранить профиль' }).click();
  await expect(page.getByText('Профиль сохранён.')).toBeVisible();
  await page.locator('.avatar-picker label').filter({ hasText: 'Женский 02' }).click();
  await expect(page.getByText('Аватар обновлён.')).toBeVisible();

  await page.locator('input[type="file"]').setInputFiles({
    name: 'avatar.png',
    mimeType: 'image/png',
    buffer: Buffer.from('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+/Yf8AAAAASUVORK5CYII=', 'base64'),
  });
  await expect(page.getByText('Фотография обновлена.')).toBeVisible();
  await expect(page.getByLabel('Текущий пароль')).toHaveCount(0);
  await expect(page.getByText('Не менее 6 символов.')).toBeVisible();
  await expect(page.getByText(/байт|до\s+\d+\s+символ/i)).toHaveCount(0);
  await expect(page.getByLabel('Пароль', { exact: true })).toHaveAttribute('minlength', '6');
  await expect(page.getByLabel('Пароль', { exact: true })).not.toHaveAttribute('maxlength', /.+/);
  const sixCodePoints = '🎅🎄🎁🎄🎅🎁';
  await page.getByLabel('Пароль', { exact: true }).fill(sixCodePoints);
  await page.getByRole('button', { name: 'Задать пароль' }).click();

  await expect(page.getByText('Пароль изменён.')).toBeVisible();
  expect(calls.some((call) => call.path === '/api/profile' && call.method === 'PATCH')).toBe(true);
  expect(calls.some((call) => call.path === '/api/profile/avatar/preset' && call.method === 'PUT')).toBe(true);
  expect(calls.some((call) => call.path === '/api/profile/avatar' && call.method === 'POST')).toBe(true);
  const setPassword = calls.find((call) => call.path === '/api/auth/password');
  expect(setPassword?.body).toEqual({ newPassword: sixCodePoints });
});

test('email password recovery entry is absent; reset requires a fragment token', async ({ page }) => {
  const { calls } = await installApi(page);
  await page.goto('/login');
  await expect(page.locator('a[href*="forgot-password"]')).toHaveCount(0);

  await page.goto('/forgot-password');
  await expect(page.getByRole('heading', { name: 'Страница не найдена' })).toBeVisible();
  await page.goto('/reset-password?token=reset-secret');
  await expect(page.getByRole('heading', { name: 'Новый пароль' })).toBeVisible();
  await expect(page.getByRole('alert')).toContainText('Ссылка отсутствует');
  await expect(page.locator('form')).toHaveCount(0);

  expect(calls.some((call) => call.path.includes('/auth/password/reset'))).toBe(false);
});

test('guest admin route redirects to login with returnTo', async ({ page }) => {
  await installApi(page);
  await page.goto('/admin/users');
  await expect(page.locator('input[type="email"]')).toBeVisible();
  await expect(page.locator('input[type="password"]')).toBeVisible();
  const url = new URL(page.url());
  expect(url.pathname).toBe('/admin/users');
  await expect(page.locator('a[href*="returnTo=%2Fadmin%2Fusers"]')).toHaveCount(3);
});

test('ordinary users do not see admin navigation and are denied a direct admin route', async ({ page }) => {
  const { calls } = await installApi(page, { user });
  await page.goto('/');
  await expect(page.getByRole('link', { name: /Пользователи/ })).toHaveCount(0);
  await page.goto('/admin/users');
  await expect(page.getByRole('alert')).toContainText('нет доступа');
  await expect(page.getByText('anya@example.com')).toHaveCount(0);
  expect(calls.some((call) => call.path.startsWith('/api/admin/'))).toBe(false);
});

test('administrator manages users, roles, wishlists and password reset links', async ({ page }) => {
  const admin: MockUser = { ...user, id: '00000000-0000-4000-8000-000000000001', email: 'admin@example.com', role: 'admin', firstName: 'Admin' };
  const target: MockUser = { ...user, id: '00000000-0000-4000-8000-000000000002', email: 'member@example.com', firstName: 'Mila' };
  const gameInfo = { game: { id: '00000000-0000-4000-8000-000000000003', name: 'Secret game', state: 'drawn' as const }, wishlist: { wants: 'A book', avoids: 'Candles', confirmed: true }, recipient: { id: 'member-2', firstName: 'Ivan', lastName: 'Ivanov' } };
  const pendingGame = { game: { id: '00000000-0000-4000-8000-000000000006', name: 'Pending game', state: 'preparing' as const }, wishlist: { wants: '', avoids: '', confirmed: false }, recipient: null };
  const adminUserDetails = {
    [target.id]: { user: { ...target, authMethods: ['email', 'google', 'yandex'] as ('email' | 'google' | 'yandex')[] }, adminCount: 1, games: [gameInfo, pendingGame] },
  };
  const { calls } = await installApi(page, {
    user: admin,
    adminUsers: [
      { ...admin, createdAt: '2026-01-01T00:00:00Z' },
      { ...target, createdAt: '2026-01-02T00:00:00Z' },
    ],
    adminUserDetails,
  });
  page.on('dialog', (dialog) => dialog.accept());
  await page.goto('/admin/users');
  await expect(page.getByRole('heading', { name: 'Пользователи' })).toBeVisible();
  await page.getByRole('link', { name: /Mila/ }).click();
  await expect(page.getByRole('heading', { name: 'Данные профиля' })).toBeVisible();
  await expect(page.getByLabel('Email')).toHaveValue('member@example.com');
  await expect(page.getByLabel('Email')).toHaveAttribute('readonly', '');
  await expect(page.getByText('A book')).toBeVisible();
  await expect(page.getByText('Candles')).toBeVisible();
  await expect(page.getByText(/Почта и пароль, Google, Яндекс/)).toBeVisible();
  const recipient = page.locator(`#admin-recipient-${gameInfo.game.id}`);
  const revealRecipient = page.locator('.admin-recipient-toggle').first();
  await expect(revealRecipient).toHaveAccessibleName('Показать получателя');
  await expect(recipient).toHaveAttribute('aria-hidden', 'true');
  await expect(recipient).toHaveClass('admin-recipient-hidden');
  await expect(recipient).toHaveCSS('filter', 'blur(7px)');
  await expect(revealRecipient).toHaveAttribute('aria-expanded', 'false');
  await revealRecipient.click();
  await expect(recipient).toHaveText('Ivan Ivanov');
  await expect(recipient).toHaveAttribute('aria-hidden', 'false');
  await expect(revealRecipient).toHaveAttribute('aria-expanded', 'true');
  await expect(revealRecipient).toHaveAccessibleName('Скрыть');
  await revealRecipient.focus();
  await page.keyboard.press('Space');
  await expect(recipient).toHaveAttribute('aria-hidden', 'true');
  await expect(revealRecipient).toHaveAttribute('aria-expanded', 'false');
  await revealRecipient.focus();
  await page.keyboard.press('Enter');
  await expect(recipient).toHaveAttribute('aria-hidden', 'false');
  await page.reload();
  await expect(page.locator(`#admin-recipient-${gameInfo.game.id}`)).toHaveAttribute('aria-hidden', 'true');
  await expect(page.getByText('Ещё не назначен')).toBeVisible();

  await page.getByLabel('Имя', { exact: true }).fill('Mila edited');
  await page.getByRole('button', { name: 'Сохранить профиль' }).click();
  await expect(page.getByRole('status')).toContainText('Данные пользователя сохранены');
  const profileUpdate = calls.find((call) => call.path === `/api/admin/users/${target.id}` && call.method === 'PATCH');
  expect(profileUpdate?.body).toEqual({ firstName: 'Mila edited' });

  await page.getByRole('button', { name: 'Назначить администратором' }).click();
  await expect(page.getByText('Текущая роль: Администратор')).toBeVisible();
  await expect(page.locator('.form-card .button-outline').first()).toBeEnabled();
  expect(calls.some((call) => call.path === `/api/admin/users/${target.id}/role` && call.method === 'PUT' && call.body?.role === 'admin')).toBe(true);

  await page.getByRole('button', { name: 'Создать ссылку сброса' }).click();
  const linkField = page.getByLabel('Одноразовая ссылка');
  await expect(linkField).toHaveValue(/\/reset-password#one-time-reset-token$/);
  await expect(page.getByRole('status')).toContainText('Ссылка не истекает');
  await expect(page.getByRole('status')).toContainText('первого успешного сброса');
  const resetLink = await linkField.inputValue();
  await page.goto('/login');
  await page.goto(resetLink);
  await expect(page.getByRole('heading', { name: 'Новый пароль' })).toBeVisible();
  await expect.poll(() => page.evaluate(() => window.location.hash)).toBe('');
  await page.locator('#reset-new-password').fill('new-secure-pass');
  await page.locator('#reset-confirm-password').fill('new-secure-pass');
  await page.locator('form button[type="submit"]').click();
  await expect(page.getByRole('status')).toContainText('Пароль изменён');
  expect(calls.some((call) => call.path === '/api/auth/password/reset' && call.method === 'POST' && call.body?.token === 'one-time-reset-token')).toBe(true);

  await page.goto('/login');
  await page.goto(resetLink);
  await page.locator('#reset-new-password').fill('another-secure-pass');
  await page.locator('#reset-confirm-password').fill('another-secure-pass');
  await page.locator('form button[type="submit"]').click();
  await expect(page.getByRole('alert')).toContainText('Reset token already used');
});

test('admin can open any game, remove a non-creator before draw and cannot remove creator or drawn members', async ({ page }) => {
  const admin: MockUser = { ...user, id: '00000000-0000-4000-8000-000000000001', email: 'admin@example.com', role: 'admin' };
  const preparing = { id: '00000000-0000-4000-8000-000000000004', name: 'Preparing game', state: 'preparing' as const };
  const drawn = { id: '00000000-0000-4000-8000-000000000005', name: 'Drawn game', state: 'drawn' as const };
  const makeParticipants = (canRemove: boolean) => [
    { id: 'creator-1', email: 'creator@example.com', firstName: 'Chris', lastName: 'Creator', avatarUrl: '/avatars/male-01.png', isCreator: true, ready: true, canRemove: false },
    { id: 'member-1', email: 'member@example.com', firstName: 'Morgan', lastName: 'Member', avatarUrl: '/avatars/female-01.png', isCreator: false, ready: true, canRemove },
  ];
  const { calls } = await installApi(page, {
    user: admin,
    adminGames: [
      { ...preparing, creator: { id: 'creator-1', name: 'Chris Creator' }, memberCount: 2, createdAt: '2026-01-01T00:00:00Z' },
      { ...drawn, creator: { id: 'creator-1', name: 'Chris Creator' }, memberCount: 2, createdAt: '2026-01-02T00:00:00Z' },
    ],
    adminGameDetails: {
      [preparing.id]: { game: preparing, creatorId: 'creator-1', participants: makeParticipants(true) },
      [drawn.id]: { game: drawn, creatorId: 'creator-1', participants: makeParticipants(false) },
    },
  });
  let dialogs = 0;
  page.on('dialog', async (dialog) => { dialogs++; await dialog.accept(); });
  await page.goto('/admin/games');
  await expect(page.getByRole('heading', { name: 'Игры' })).toBeVisible();
  await expect(page.getByText('Preparing game')).toBeVisible();
  await expect(page.getByText('Drawn game')).toBeVisible();
  await page.getByRole('link', { name: 'Preparing game' }).click();
  await expect(page.getByText('Chris Creator')).toBeVisible();
  const creatorRow = page.locator('.admin-row').filter({ hasText: 'creator@example.com' });
  await expect(creatorRow.getByRole('button', { name: 'Исключить' })).toHaveCount(0);
  const memberRow = page.locator('.admin-row').filter({ hasText: 'member@example.com' });
  await memberRow.getByRole('button', { name: 'Исключить' }).click();
  await expect(page.getByRole('status')).toContainText('Участник исключён');
  await expect(page.getByText('member@example.com')).toHaveCount(0);
  expect(dialogs).toBe(1);
  expect(calls.some((call) => call.path === `/api/admin/games/${preparing.id}/participants/member-1` && call.method === 'DELETE')).toBe(true);

  await page.goto(`/admin/games/${drawn.id}`);
  await expect(page.getByRole('heading', { name: 'Drawn game' })).toBeVisible();
  await expect(page.getByRole('button', { name: 'Исключить' })).toHaveCount(0);
});

test('главная страница не переполняет мобильный экран и поддерживает пропуск к содержимому', async ({ page }) => {
  await page.setViewportSize({ width: 375, height: 812 });
  await installApi(page);
  await page.goto('/');
  await expect(page.getByRole('heading', { name: /Подарки уже ждут своего Санту/ })).toBeVisible();
  await expect(page.locator('link[rel="icon"]')).toHaveAttribute('href', '/santa-icon.png');

  const dimensions = await page.evaluate(() => ({ viewport: window.innerWidth, document: document.documentElement.scrollWidth }));
  expect(dimensions.document).toBeLessThanOrEqual(dimensions.viewport);
  await page.keyboard.press('Tab');
  await expect(page.getByRole('link', { name: 'К содержимому' })).toBeFocused();
});
