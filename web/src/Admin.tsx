import { useEffect, useState, type FormEvent } from 'react';
import { api, ApiError } from './lib/api';
import type { User } from './lib/types';

type Navigate = (to: string, replace?: boolean) => void;
type AdminUser = Pick<User, 'id' | 'email' | 'firstName' | 'lastName' | 'gender' | 'birthDate' | 'avatarUrl' | 'role' | 'hasPassword'> & { createdAt: string };
type AuthMethod = 'email' | 'google' | 'yandex';
type UserDetails = {
  user: User & { authMethods: AuthMethod[] };
  adminCount: number;
  games: { game: { id: string; name: string; state: 'preparing' | 'drawn' }; wishlist: { wants: string; avoids: string; confirmed: boolean }; recipient: { id: string; firstName: string; lastName: string } | null }[];
};
type AdminGame = { id: string; name: string; state: 'preparing' | 'drawn'; creator: { id: string; name: string }; memberCount: number; createdAt: string };
type GameDetails = { game: { id: string; name: string; state: 'preparing' | 'drawn' }; creatorId: string; participants: { id: string; email: string; firstName: string; lastName: string; avatarUrl: string; isCreator: boolean; ready: boolean; canRemove: boolean }[] };

function message(error: unknown) {
  return error instanceof ApiError ? error.message : 'Не удалось выполнить запрос. Попробуйте ещё раз.';
}

function AdminLink({ to, children, onNavigate }: { to: string; children: React.ReactNode; onNavigate: Navigate }) {
  return <a href={to} onClick={(event) => { if (event.button === 0 && !event.metaKey && !event.ctrlKey && !event.shiftKey && !event.altKey) { event.preventDefault(); onNavigate(to); } }}>{children}</a>;
}

function AdminHeading({ title, children }: { title: string; children?: React.ReactNode }) {
  return <header className="admin-heading"><div><p className="eyebrow">АДМИНИСТРИРОВАНИЕ</p><h1>{title}</h1></div>{children}</header>;
}

function AdminError({ children }: { children: string }) {
  return <div className="notice notice-error" role="alert"><span aria-hidden="true">!</span><p>{children}</p></div>;
}

function RecipientReveal({ gameId, name }: { gameId: string; name: string }) {
  const [shown, setShown] = useState(false);
  const recipientId = `admin-recipient-${gameId}`;
  return <p><strong>Получатель:</strong> <span id={recipientId} className={shown ? undefined : 'admin-recipient-hidden'} aria-hidden={!shown}>{name}</span> <button className="button button-outline admin-recipient-toggle" type="button" aria-expanded={shown} aria-controls={recipientId} onClick={() => setShown((value) => !value)}>{shown ? 'Скрыть' : 'Показать получателя'}</button></p>;
}

export function AdminPage({ path, csrfToken, currentUserId, onNavigate }: { path: string; csrfToken: string; currentUserId: string; onNavigate: Navigate }) {
  const userMatch = path.match(/^\/admin\/users\/([0-9a-f-]+)$/i);
  const gameMatch = path.match(/^\/admin\/games\/([0-9a-f-]+)$/i);
  if (userMatch) return <UserPage id={userMatch[1]} csrfToken={csrfToken} currentUserId={currentUserId} onNavigate={onNavigate} />;
  if (gameMatch) return <GamePage id={gameMatch[1]} csrfToken={csrfToken} onNavigate={onNavigate} />;
  if (path === '/admin/games') return <GamesPage onNavigate={onNavigate} />;
  return <UsersPage onNavigate={onNavigate} />;
}

function UsersPage({ onNavigate }: { onNavigate: Navigate }) {
  const [users, setUsers] = useState<AdminUser[] | null>(null);
  const [error, setError] = useState('');
  const [query, setQuery] = useState('');
  const [retry, setRetry] = useState(0);
  useEffect(() => {
    const controller = new AbortController();
    setUsers(null); setError('');
    api<{ users: AdminUser[] }>('/admin/users', { signal: controller.signal }).then((result) => setUsers(result.users)).catch((reason: unknown) => { if (!controller.signal.aborted) setError(message(reason)); });
    return () => controller.abort();
  }, [retry]);
  const filtered = (users || []).filter((user) => `${user.firstName || ''} ${user.lastName || ''} ${user.email}`.toLocaleLowerCase().includes(query.toLocaleLowerCase()));
  return <section className="admin-page">
    <AdminHeading title="Пользователи"><nav className="admin-tabs" aria-label="Разделы админ панели"><AdminLink to="/admin/users" onNavigate={onNavigate}>Пользователи</AdminLink><AdminLink to="/admin/games" onNavigate={onNavigate}>Игры</AdminLink></nav></AdminHeading>
    <label className="admin-search">Поиск по имени или email<input value={query} onChange={(event) => setQuery(event.target.value)} type="search" /></label>
    {users === null && !error && <div className="loading" role="status">Загружаем пользователей…</div>}
    {error && <><AdminError>{error}</AdminError><button className="button button-outline" onClick={() => setRetry((value) => value + 1)}>Повторить</button></>}
    {users && filtered.length === 0 && <div className="empty-card"><div><h2>{users.length ? 'Ничего не найдено' : 'Пользователей пока нет'}</h2><p>{users.length ? 'Измените запрос поиска.' : 'Список пользователей пуст.'}</p></div></div>}
    {!!filtered.length && <div className="admin-list" aria-label="Список пользователей">{filtered.map((user) => <article className="admin-row" key={user.id}>
      <img src={user.avatarUrl} alt="" /><div className="admin-row-main"><AdminLink to={`/admin/users/${user.id}`} onNavigate={onNavigate}><strong>{[user.firstName, user.lastName].filter(Boolean).join(' ') || 'Без имени'}</strong></AdminLink><span>{user.email}</span></div><span className={`badge ${user.role === 'admin' ? 'badge-ready' : 'badge-wait'}`}>{user.role === 'admin' ? 'Администратор' : 'Пользователь'}</span>
    </article>)}</div>}
  </section>;
}

function UserPage({ id, csrfToken, currentUserId, onNavigate }: { id: string; csrfToken: string; currentUserId: string; onNavigate: Navigate }) {
  const [details, setDetails] = useState<UserDetails | null>(null);
  const [error, setError] = useState('');
  const [notice, setNotice] = useState('');
  const [retry, setRetry] = useState(0);
  const [busy, setBusy] = useState(false);
  const [resetLink, setResetLink] = useState('');
  useEffect(() => {
    const controller = new AbortController();
    setDetails(null); setError('');
    api<UserDetails>(`/admin/users/${encodeURIComponent(id)}`, { signal: controller.signal }).then(setDetails).catch((reason: unknown) => { if (!controller.signal.aborted) setError(message(reason)); });
    return () => controller.abort();
  }, [id, retry]);

  async function saveProfile(event: FormEvent<HTMLFormElement>) {
    event.preventDefault(); if (!details) return;
    setBusy(true); setError(''); setNotice('');
    const form = new FormData(event.currentTarget);
    const body: Record<string, string> = {};
    for (const field of ['firstName', 'lastName', 'gender', 'birthDate'] as const) {
      const value = String(form.get(field) || '');
      if (value !== (details.user[field] || '')) body[field] = value;
    }
    if (Object.keys(body).length === 0) { setBusy(false); setNotice('Нет изменений.'); return; }
    try {
      const result = await api<{ user: User }>(`/admin/users/${encodeURIComponent(id)}`, { method: 'PATCH', csrfToken, body });
      setDetails({ ...details, user: { ...result.user, authMethods: details.user.authMethods } }); setNotice('Данные пользователя сохранены.');
    } catch (reason) { setError(message(reason)); } finally { setBusy(false); }
  }

  async function updateRole(role: User['role']) {
    if (!details || role === details.user.role) return;
    if (!window.confirm(role === 'admin' ? 'Назначить пользователя администратором?' : 'Снять роль администратора?')) return;
    setBusy(true); setError(''); setNotice('');
    try {
      await api(`/admin/users/${encodeURIComponent(id)}/role`, { method: 'PUT', csrfToken, body: { role } });
      setDetails({ ...details, user: { ...details.user, role }, adminCount: details.adminCount + (role === 'admin' ? 1 : -1) }); setNotice(role === 'admin' ? 'Роль администратора назначена.' : 'Роль администратора снята.');
    } catch (reason) { setError(message(reason)); } finally { setBusy(false); }
  }

  async function createResetLink() {
    if (!window.confirm('Создать одноразовую ссылку для сброса пароля без срока действия? Создание новой ссылки отменит предыдущую.')) return;
    setBusy(true); setError(''); setResetLink(''); setNotice('');
    try {
      const result = await api<{ token: string }>(`/admin/users/${encodeURIComponent(id)}/password/reset`, { method: 'POST', csrfToken, body: {} });
      setResetLink(`${window.location.origin}/reset-password#${result.token}`);
      setNotice('Ссылка не истекает и станет недействительной после первого успешного сброса пароля. Передайте её пользователю по защищённому каналу.');
    } catch (reason) { setError(message(reason)); } finally { setBusy(false); }
  }

  async function copyLink() {
    try { await navigator.clipboard.writeText(resetLink); setNotice('Ссылка скопирована.'); }
    catch { setNotice('Скопируйте ссылку из поля ниже.'); }
  }

  if (error && !details) return <section className="admin-page"><AdminError>{error}</AdminError><button className="button button-outline" onClick={() => setRetry((value) => value + 1)}>Повторить</button></section>;
  if (!details) return <div className="loading" role="status">Загружаем пользователя…</div>;
  const { user, games } = details;
  const canDemote = user.role === 'admin' && currentUserId !== user.id && details.adminCount > 1;
  return <section className="admin-page">
    <AdminHeading title="Пользователь"><AdminLink to="/admin/users" onNavigate={onNavigate}>← К списку</AdminLink></AdminHeading>
    {error && <AdminError>{error}</AdminError>}{notice && <div className="notice" role="status"><span aria-hidden="true">✓</span><p>{notice}</p></div>}
    <div className="admin-columns">
      <form className="form-card form-stack" onSubmit={saveProfile}>
        <h2>Данные профиля</h2><label htmlFor="admin-email">Email</label><input id="admin-email" value={user.email} readOnly />
        <p><strong>Способы входа:</strong> {user.authMethods.map((method) => ({ email: 'Почта и пароль', google: 'Google', yandex: 'Яндекс' })[method]).join(', ') || 'Не указаны'}</p>
        <div className="form-grid two-col"><div><label htmlFor="admin-first">Имя</label><input id="admin-first" name="firstName" defaultValue={user.firstName || ''} maxLength={100} /></div><div><label htmlFor="admin-last">Фамилия</label><input id="admin-last" name="lastName" defaultValue={user.lastName || ''} maxLength={100} /></div></div>
        <div className="form-grid two-col"><div><label htmlFor="admin-gender">Пол</label><select id="admin-gender" name="gender" defaultValue={user.gender || 'unspecified'}><option value="male">Мужской</option><option value="female">Женский</option><option value="unspecified">Не указан</option></select></div><div><label htmlFor="admin-birth">Дата рождения</label><input id="admin-birth" name="birthDate" type="date" defaultValue={user.birthDate || ''} /></div></div>
        <button className="button button-primary" type="submit" disabled={busy}>{busy ? 'Сохраняем…' : 'Сохранить профиль'}</button>
        <div className="admin-divider" />
        <h2>Роль</h2><p>Текущая роль: <strong>{user.role === 'admin' ? 'Администратор' : 'Пользователь'}</strong></p>
        {user.role === 'user' ? <button className="button button-outline" type="button" disabled={busy} onClick={() => updateRole('admin')}>Назначить администратором</button> : <button className="button button-outline" type="button" disabled={busy || !canDemote} onClick={() => updateRole('user')}>{currentUserId === user.id ? 'Нельзя снять собственную роль' : details.adminCount <= 1 ? 'Нельзя снять роль последнего администратора' : 'Снять роль администратора'}</button>}
        <div className="admin-divider" />
        <h2>Сброс пароля</h2><p className="field-hint">Будет создана одноразовая ссылка без срока действия. Передайте её пользователю по защищённому каналу.</p>
        <button className="button button-outline" type="button" disabled={busy} onClick={createResetLink}>Создать ссылку сброса</button>
        {resetLink && <div className="form-stack"><label htmlFor="reset-link">Одноразовая ссылка</label><input id="reset-link" value={resetLink} readOnly onFocus={(event) => event.currentTarget.select()} /><button className="button button-outline" type="button" onClick={copyLink}>Скопировать ссылку</button></div>}
      </form>
      <div className="admin-card"><h2>Игры пользователя</h2>
        {games.length === 0 ? <p className="field-hint">Пользователь ещё не участвует в играх.</p> : games.map(({ game, wishlist, recipient }) => <article className="admin-game-detail" key={game.id}>
          <h3><AdminLink to={`/admin/games/${game.id}`} onNavigate={onNavigate}>{game.name}</AdminLink></h3><span className="badge">{game.state === 'drawn' ? 'Жеребьёвка проведена' : 'Подготовка'}</span>
          <h4>Вишлист</h4><p><strong>Хочет:</strong> {wishlist.wants || 'Не указано'}</p><p><strong>Не хочет:</strong> {wishlist.avoids || 'Не указано'}</p>
          {recipient ? <RecipientReveal gameId={game.id} name={`${recipient.firstName} ${recipient.lastName}`} /> : <p><strong>Получатель:</strong> Ещё не назначен</p>}
        </article>)}
      </div>
    </div>
  </section>;
}

function GamesPage({ onNavigate }: { onNavigate: Navigate }) {
  const [games, setGames] = useState<AdminGame[] | null>(null); const [error, setError] = useState(''); const [retry, setRetry] = useState(0);
  useEffect(() => { const controller = new AbortController(); setGames(null); setError(''); api<{ games: AdminGame[] }>('/admin/games', { signal: controller.signal }).then((result) => setGames(result.games)).catch((reason: unknown) => { if (!controller.signal.aborted) setError(message(reason)); }); return () => controller.abort(); }, [retry]);
  return <section className="admin-page"><AdminHeading title="Игры"><nav className="admin-tabs" aria-label="Разделы админ панели"><AdminLink to="/admin/users" onNavigate={onNavigate}>Пользователи</AdminLink><AdminLink to="/admin/games" onNavigate={onNavigate}>Игры</AdminLink></nav></AdminHeading>
    {games === null && !error && <div className="loading" role="status">Загружаем игры…</div>}{error && <><AdminError>{error}</AdminError><button className="button button-outline" onClick={() => setRetry((value) => value + 1)}>Повторить</button></>}
    {games?.length === 0 && <div className="empty-card"><div><h2>Игр пока нет</h2><p>Список игр пуст.</p></div></div>}
    {!!games?.length && <div className="admin-list">{games.map((game) => <article className="admin-row" key={game.id}><div className="game-icon" aria-hidden="true">🎄</div><div className="admin-row-main"><AdminLink to={`/admin/games/${game.id}`} onNavigate={onNavigate}><strong>{game.name}</strong></AdminLink><span>Создатель: {game.creator.name}</span></div><span className="badge">{game.state === 'drawn' ? 'Жеребьёвка проведена' : 'Подготовка'}</span><span className="admin-row-meta">Участников: {game.memberCount}</span></article>)}</div>}
  </section>;
}

function GamePage({ id, csrfToken, onNavigate }: { id: string; csrfToken: string; onNavigate: Navigate }) {
  const [details, setDetails] = useState<GameDetails | null>(null); const [error, setError] = useState(''); const [notice, setNotice] = useState(''); const [retry, setRetry] = useState(0);
  useEffect(() => { const controller = new AbortController(); setDetails(null); setError(''); api<GameDetails>(`/admin/games/${encodeURIComponent(id)}`, { signal: controller.signal }).then(setDetails).catch((reason: unknown) => { if (!controller.signal.aborted) setError(message(reason)); }); return () => controller.abort(); }, [id, retry]);
  async function removeParticipant(participantId: string) {
    if (!window.confirm('Исключить участника из игры? Его вишлист и связанные данные игры будут удалены.')) return;
    setError(''); setNotice('');
    try { await api<void>(`/admin/games/${encodeURIComponent(id)}/participants/${encodeURIComponent(participantId)}`, { method: 'DELETE', csrfToken }); setNotice('Участник исключён.'); setRetry((value) => value + 1); }
    catch (reason) { setError(message(reason)); }
  }
  if (error && !details) return <section className="admin-page"><AdminError>{error}</AdminError><button className="button button-outline" onClick={() => setRetry((value) => value + 1)}>Повторить</button></section>;
  if (!details) return <div className="loading" role="status">Загружаем игру…</div>;
  return <section className="admin-page"><AdminHeading title={details.game.name}><AdminLink to="/admin/games" onNavigate={onNavigate}>← К списку игр</AdminLink></AdminHeading>
    <p className="lead">{details.game.state === 'drawn' ? 'Жеребьёвка проведена' : 'Подготовка'} · Участников: {details.participants.length}</p>
    {error && <AdminError>{error}</AdminError>}{notice && <div className="notice" role="status"><span aria-hidden="true">✓</span><p>{notice}</p></div>}
    <div className="admin-list">{details.participants.map((participant) => <article className="admin-row" key={participant.id}><img src={participant.avatarUrl} alt="" /><div className="admin-row-main"><strong>{[participant.firstName, participant.lastName].filter(Boolean).join(' ') || 'Без имени'}</strong><span>{participant.email}</span></div>{participant.isCreator && <span className="badge badge-ready">Создатель</span>}<span className="admin-row-meta">{participant.ready ? 'Готов к жеребьёвке' : 'Не заполнил вишлист'}</span>{participant.canRemove && <button className="button button-outline" type="button" onClick={() => removeParticipant(participant.id)}>Исключить</button>}</article>)}</div>
  </section>;
}

export function ResetPasswordPage({ onNavigate }: { onNavigate: Navigate }) {
  const [token, setToken] = useState(() => window.location.hash.slice(1)); const [password, setPassword] = useState(''); const [confirm, setConfirm] = useState(''); const [error, setError] = useState(''); const [messageText, setMessageText] = useState(''); const [busy, setBusy] = useState(false);
  useEffect(() => {
    if (window.location.hash) window.history.replaceState({}, '', `${window.location.pathname}${window.location.search}`);
  }, []);
  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault(); setError(''); setMessageText('');
    if (password.length < 6 || password.length > 128) { setError('Пароль должен содержать от 6 до 128 символов.'); return; }
    if (password !== confirm) { setError('Пароли не совпадают.'); return; }
    setBusy(true);
    try { await api<void>('/auth/password/reset', { method: 'POST', body: { token, newPassword: password } }); setToken(''); setPassword(''); setConfirm(''); setMessageText('Пароль изменён. Теперь войдите с новым паролем.'); }
    catch (reason) { setError(message(reason)); } finally { setBusy(false); }
  }
  return <section className="auth-card"><p className="eyebrow">СБРОС ПАРОЛЯ</p><h1>Новый пароль</h1>
    {messageText ? <><div className="notice" role="status"><span aria-hidden="true">✓</span><p>{messageText}</p></div><button className="button button-primary" onClick={() => onNavigate('/login')}>Перейти ко входу</button></> : !token ? <><AdminError>Ссылка отсутствует, истекла или уже использована. Запросите новую у администратора.</AdminError><button className="button button-outline" onClick={() => onNavigate('/login')}>Ко входу</button></> : <form className="form-stack" onSubmit={submit}>
      <label htmlFor="reset-new-password">Новый пароль</label><input id="reset-new-password" type="password" autoComplete="new-password" minLength={6} maxLength={128} value={password} onChange={(event) => setPassword(event.target.value)} required />
      <label htmlFor="reset-confirm-password">Повторите пароль</label><input id="reset-confirm-password" type="password" autoComplete="new-password" minLength={6} maxLength={128} value={confirm} onChange={(event) => setConfirm(event.target.value)} required />
      {error && <AdminError>{error}</AdminError>}<button className="button button-primary" type="submit" disabled={busy}>{busy ? 'Сохраняем…' : 'Сохранить пароль'}</button>
    </form>}
  </section>;
}
