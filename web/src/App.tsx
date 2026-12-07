import {
  createContext,
  type ChangeEvent,
  type FormEvent,
  type PropsWithChildren,
  useCallback,
  useContext,
  useEffect,
  useRef,
  useState,
} from 'react';
import { api, ApiError } from './lib/api';
import { AdminPage, ResetPasswordPage } from './Admin';
import type { Exclusion, Game, Participant, User, Wishlist } from './lib/types';

type Session = { user: User | null; csrfToken?: string };
type InvitePreview = { game: Pick<Game, 'id' | 'name'>; status: 'active' };
type Navigation = (to: string, replace?: boolean) => void;
type ConfirmedInvite = { token: string; confirmed: true };

const NavigationContext = createContext<Navigation>(() => undefined);
const inviteIntentKey = 'secret-santa.confirmed-invite';
const avatarIds = [
  'male-01', 'male-02', 'male-03', 'male-04', 'male-05',
  'female-01', 'female-02', 'female-03', 'female-04', 'female-05',
];

function useLocationPath() {
  const [location, setLocation] = useState(() => window.location.pathname + window.location.search);
  useEffect(() => {
    const update = () => setLocation(window.location.pathname + window.location.search);
    window.addEventListener('popstate', update);
    return () => window.removeEventListener('popstate', update);
  }, []);
  const navigate = useCallback<Navigation>((to, replace = false) => {
    if (replace) window.history.replaceState({}, '', to);
    else window.history.pushState({}, '', to);
    setLocation(window.location.pathname + window.location.search);
    window.scrollTo({ top: 0, behavior: 'auto' });
    requestAnimationFrame(() => document.getElementById('main-content')?.focus());
  }, []);
  return { location, navigate };
}

function Link({ to, children, className, ...props }: PropsWithChildren<{
  to: string;
  className?: string;
  'aria-label'?: string;
}>) {
  const navigate = useContext(NavigationContext);
  return <a href={to} className={className} {...props} onClick={(event) => {
    if (event.button !== 0 || event.metaKey || event.ctrlKey || event.shiftKey || event.altKey) return;
    event.preventDefault();
    navigate(to);
  }}>{children}</a>;
}

function errorMessage(error: unknown) {
  if (error instanceof ApiError) {
    const messages: Record<string, string> = {
      email_conflict: 'Аккаунт с этой почтой уже существует. Войдите прежним способом.',
      invalid_credentials: 'Неверная почта или пароль.',
      invalid_invite: 'Ссылка недействительна или уже закрыта.',
      draw_impossible: 'С этими исключениями невозможно распределить всех участников. Измените пары и попробуйте снова.',
      not_ready: 'Сначала заполните профиль и подтвердите вишлист.',
      unauthorized: 'Войдите в аккаунт, чтобы продолжить.',
      forbidden: 'У вас нет доступа к этому разделу.',
      invalid_token: 'Ссылка недействительна или срок её действия истёк.',
      validation_failed: 'Проверьте введённые данные.',
    };
    return messages[error.code] || error.message;
  }
  return 'Не удалось связаться с сервером. Проверьте соединение и попробуйте ещё раз.';
}

function Button({ children, className = '', ...props }: PropsWithChildren<React.ButtonHTMLAttributes<HTMLButtonElement>>) {
  return <button className={`button ${className}`} {...props}>{children}</button>;
}

function Loading({ label = 'Загружаем…' }: { label?: string }) {
  return <div className="loading" role="status" aria-live="polite"><span className="spinner" aria-hidden="true" />{label}</div>;
}

function Notice({ children, error = false }: PropsWithChildren<{ error?: boolean }>) {
  return <div className={`notice${error ? ' notice-error' : ''}`} role={error ? 'alert' : 'status'}><span aria-hidden="true">{error ? '!' : '✦'}</span><p>{children}</p></div>;
}

function EmptyState({ title, children }: PropsWithChildren<{ title: string }>) {
  return <div className="empty-card"><span aria-hidden="true">🎁</span><div><h3>{title}</h3><p>{children}</p></div></div>;
}

function oauthHref(provider: 'google' | 'yandex', returnTo: string) {
  return `/api/auth/oauth/${provider}/start?returnTo=${encodeURIComponent(returnTo)}`;
}

function safeReturnTo(value: string | null) {
  if (!value?.startsWith('/') || value.startsWith('//')) return '/';
  const url = new URL(value, window.location.origin);
  return url.origin === window.location.origin ? `${url.pathname}${url.search}${url.hash}` : '/';
}

function readConfirmedInvite(): ConfirmedInvite | null {
  try {
    const value = JSON.parse(sessionStorage.getItem(inviteIntentKey) || 'null') as Partial<ConfirmedInvite> | null;
    return value?.confirmed === true && typeof value.token === 'string' && value.token.length > 0 ? value as ConfirmedInvite : null;
  } catch {
    return null;
  }
}

function saveConfirmedInvite(token: string) {
  try {
    sessionStorage.setItem(inviteIntentKey, JSON.stringify({ token, confirmed: true } satisfies ConfirmedInvite));
    return true;
  } catch {
    return false;
  }
}

function clearConfirmedInvite(token?: string) {
  try {
    const current = readConfirmedInvite();
    if (!token || current?.token === token) sessionStorage.removeItem(inviteIntentKey);
  } catch {
    // Storage may be disabled; the in-memory intent is cleared by the caller.
  }
}

function decodePathToken(token: string) {
  try { return decodeURIComponent(token); }
  catch { return token; }
}

function passwordValidationMessage(password: FormDataEntryValue | null) {
  return [...String(password || '')].length < 6 ? 'Пароль должен содержать не менее 6 символов.' : '';
}

function randomAvatar(gender: 'male' | 'female' | 'unspecified') {
  const suitable = gender === 'unspecified' ? avatarIds : avatarIds.filter((avatar) => avatar.startsWith(`${gender}-`));
  return suitable[Math.floor(Math.random() * suitable.length)];
}

function authLink(mode: 'login' | 'register', returnTo: string) {
  return `/${mode}?returnTo=${encodeURIComponent(returnTo)}`;
}

function AuthPage({
  mode,
  returnTo,
  onAuthenticated,
  hasConfirmedInvite,
  onCancelInvite,
}: {
  mode: 'login' | 'register';
  returnTo: string;
  onAuthenticated: (session: Session) => void;
  hasConfirmedInvite: boolean;
  onCancelInvite: () => void;
}) {
  const navigate = useContext(NavigationContext);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const [photoError, setPhotoError] = useState('');
  const [createdSession, setCreatedSession] = useState<Session | null>(null);
  const [gender, setGender] = useState<'male' | 'female' | 'unspecified'>('male');
  const [selectedAvatar, setSelectedAvatar] = useState(() => randomAvatar('male'));
  const [selectedPhoto, setSelectedPhoto] = useState<File | null>(null);
  const [photoPreview, setPhotoPreview] = useState('');
  const photoInput = useRef<HTMLInputElement>(null);
  const isRegister = mode === 'register';

  useEffect(() => {
    if (!selectedPhoto) { setPhotoPreview(''); return; }
    const preview = URL.createObjectURL(selectedPhoto);
    setPhotoPreview(preview);
    return () => URL.revokeObjectURL(preview);
  }, [selectedPhoto]);

  function completeRegistration(session: Session) {
    onAuthenticated(session);
    navigate(returnTo || '/');
  }

  async function uploadSelectedPhoto(session: Session, file: File) {
    const form = new FormData();
    form.append('photo', file);
    return await api<{ user: User }>('/profile/avatar', { method: 'POST', csrfToken: session.csrfToken, body: form });
  }

  function choosePhoto(event: ChangeEvent<HTMLInputElement>) {
    const input = event.currentTarget;
    const file = input.files?.[0];
    setError('');
    if (!file) return;
    if (file.size > 5 * 1024 * 1024) { setError('Файл должен быть не больше 5 МБ.'); input.value = ''; setSelectedPhoto(null); setSelectedAvatar(randomAvatar(gender)); return; }
    if (!['image/jpeg', 'image/png', 'image/webp'].includes(file.type)) { setError('Выберите изображение JPEG, PNG или WebP.'); input.value = ''; setSelectedPhoto(null); setSelectedAvatar(randomAvatar(gender)); return; }
    setSelectedPhoto(file);
    setSelectedAvatar('');
  }

  function choosePreset(avatarId: string) {
    setSelectedAvatar(avatarId);
    setSelectedPhoto(null);
    if (photoInput.current) photoInput.current.value = '';
  }

  function cancelInvite() {
    onCancelInvite();
  }

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    setError('');
    const data = new FormData(event.currentTarget);
    if (isRegister) {
      const passwordError = passwordValidationMessage(data.get('password'));
      if (passwordError) { setError(passwordError); return; }
    }
    setBusy(true);
    try {
      const result = isRegister
        ? await api<Session>('/auth/register', {
          method: 'POST',
          body: {
            email: data.get('email'),
            password: data.get('password'),
            firstName: data.get('firstName'),
            lastName: data.get('lastName'),
            gender,
            birthDate: data.get('birthDate'),
            ...(selectedPhoto ? {} : { avatarId: selectedAvatar || undefined }),
          },
        })
        : await api<Session>('/auth/login', {
          method: 'POST',
          body: { email: data.get('email'), password: data.get('password') },
        });
      if (isRegister && selectedPhoto) {
        setCreatedSession(result);
        setPhotoError('');
        try {
          const uploaded = await uploadSelectedPhoto(result, selectedPhoto);
          completeRegistration({ ...result, user: uploaded.user });
        } catch (reason) {
          setPhotoError(errorMessage(reason));
        }
      } else {
        completeRegistration(result);
      }
    } catch (reason) {
      setError(errorMessage(reason));
    } finally {
      setBusy(false);
    }
  }

  async function retryPhotoUpload() {
    if (!createdSession || !selectedPhoto) return;
    setBusy(true); setPhotoError('');
    try {
      const uploaded = await uploadSelectedPhoto(createdSession, selectedPhoto);
      completeRegistration({ ...createdSession, user: uploaded.user });
    } catch (reason) {
      setPhotoError(errorMessage(reason));
    } finally {
      setBusy(false);
    }
  }

  if (isRegister && createdSession) return <section className="auth-card auth-card-wide" aria-labelledby="signup-photo-title">
    <Link className="brand auth-brand" to="/"><img className="brand-icon" src="/santa-icon.png" alt="" />Санта<span>✳</span></Link>
    <p className="eyebrow">АККАУНТ СОЗДАН</p><h1 id="signup-photo-title">Сохраняем фотографию</h1>
    {busy && !photoError && <Loading label="Аккаунт создан. Загружаем фотографию…" />}
    {photoError && <><Notice error>Аккаунт уже создан, но фото профиля не загрузилось: {photoError}</Notice><p className="field-hint">Можно повторить загрузку или продолжить с автоматически выбранным аватаром. Приглашение сохранено.</p></>}
    <div className="form-actions"><Button className="button-outline" onClick={retryPhotoUpload} disabled={busy || !photoError}>Повторить загрузку</Button><Button className="button-primary" onClick={() => completeRegistration(createdSession)} disabled={busy}>{busy ? 'Подождите…' : 'Продолжить без фото'}</Button></div>
    {hasConfirmedInvite && <Button className="button-outline button-wide" onClick={() => { onAuthenticated(createdSession); cancelInvite(); }} disabled={busy}>Отменить присоединение к игре</Button>}
  </section>;

  return <section className={`auth-card${isRegister ? ' auth-card-wide' : ''}`} aria-labelledby="auth-title">
    <Link className="brand auth-brand" to="/"><img className="brand-icon" src="/santa-icon.png" alt="" />Санта<span>✳</span></Link>
    <p className="eyebrow">{isRegister ? 'ПРИСОЕДИНЯЙТЕСЬ К ИГРЕ' : 'РАДЫ ВИДЕТЬ СНОВА'}</p>
    <h1 id="auth-title">{isRegister ? 'Создать аккаунт' : 'Войти'}</h1>
    <p className="lead">{isRegister ? 'Заполните данные, чтобы играть с друзьями.' : 'Войдите, чтобы продолжить игру.'}</p>
    <form className="form-stack" onSubmit={submit}>
      {isRegister && <>
        <div className="two-col form-grid">
          <div><label htmlFor="firstName">Имя</label><input id="firstName" name="firstName" autoComplete="given-name" maxLength={100} required /></div>
          <div><label htmlFor="lastName">Фамилия</label><input id="lastName" name="lastName" autoComplete="family-name" maxLength={100} required /></div>
          <div><label htmlFor="gender">Пол</label><select id="gender" name="gender" value={gender} onChange={(event) => { const nextGender = event.target.value as typeof gender; setGender(nextGender); if (!selectedPhoto) setSelectedAvatar(randomAvatar(nextGender)); }} required><option value="male">Мужской</option><option value="female">Женский</option><option value="unspecified">Не указывать</option></select></div>
          <div><label htmlFor="birthDate">Дата рождения</label><input id="birthDate" name="birthDate" type="date" autoComplete="bday" max={new Date().toISOString().slice(0, 10)} required /></div>
        </div>
      </>}
      <label htmlFor="email">Электронная почта</label>
      <input id="email" name="email" type="email" autoComplete="email" placeholder="you@example.com" maxLength={254} required />
      <label htmlFor="password">Пароль</label>
      <input id="password" name="password" type="password" autoComplete={isRegister ? 'new-password' : 'current-password'} minLength={isRegister ? 6 : undefined} required />
      {isRegister && <p className="field-hint">Не менее 6 символов.</p>}
      {isRegister && <>
        <fieldset className="avatar-picker"><legend>Фото профиля</legend><p className="field-hint">Случайный новогодний аватар выбран автоматически. Можно выбрать другой или загрузить своё фото.</p>
          <div className="avatar-grid">{avatarIds.map((avatarId) => <label key={avatarId}><input type="radio" name="avatar" value={avatarId} checked={!selectedPhoto && selectedAvatar === avatarId} onChange={() => choosePreset(avatarId)} /><img src={`/avatars/${avatarId}.png`} alt={`Новогодний ${avatarId.startsWith('male') ? 'мужской' : 'женский'} аватар ${avatarId.slice(-2)}`} /><span>{avatarId.startsWith('male') ? 'Мужской' : 'Женский'} {avatarId.slice(-2)}</span></label>)}</div>
        </fieldset>
        <label className="button button-outline upload-button" htmlFor="register-photo">Загрузить своё фото</label>
        <input className="file-input" id="register-photo" ref={photoInput} type="file" accept="image/jpeg,image/png,image/webp" onChange={choosePhoto} />
        <p className="field-hint">JPEG, PNG или WebP, до 5 МБ. Фото сохранится после создания аккаунта.</p>
        {selectedPhoto && <div className="selected-photo"><img src={photoPreview} alt="Предпросмотр выбранной фотографии" /><span>{selectedPhoto.name}</span><Button type="button" className="button-outline" onClick={() => choosePreset(randomAvatar(gender))}>Убрать фото</Button></div>}
      </>}
      {error && <Notice error>{error}</Notice>}
      <Button type="submit" className="button-primary button-wide" disabled={busy}>{busy ? 'Подождите…' : isRegister ? 'Создать аккаунт' : 'Войти'}</Button>
    </form>
    <div className="divider"><span>или через аккаунт</span></div>
    <div className="provider-buttons">
      <a className="button button-outline" href={oauthHref('google', returnTo)}>Google</a>
      <a className="button button-outline" href={oauthHref('yandex', returnTo)}>Яндекс</a>
    </div>
    <p className="auth-switch">{isRegister ? 'Уже зарегистрированы?' : 'Нет аккаунта?'}{' '}
      <Link className="text-link" to={authLink(isRegister ? 'login' : 'register', returnTo)}>{isRegister ? 'Войти' : 'Зарегистрироваться'}</Link>
    </p>
    {hasConfirmedInvite && <div className="invite-auth-state"><Notice>Подтверждение присоединения сохранено. После входа вы вернётесь к приглашению.</Notice><Button type="button" className="button-outline button-wide" onClick={cancelInvite}>Отказаться от приглашения</Button></div>}
  </section>;
}

function Sidebar({ user, onLogout }: { user: User; onLogout: () => void }) {
  return <aside className="sidebar" aria-label="Навигация">
    <Link className="brand" to="/"><img className="brand-icon" src="/santa-icon.png" alt="" />Санта<span>✳</span></Link>
    <Link to="/profile" className="user-chip"><img src={user.avatarUrl} alt="" /><span><strong>{user.firstName || 'Мой профиль'}</strong><small>Профиль</small></span></Link>
    <nav aria-label="Разделы">
      <Link to="/">⌂ <span>Мои игры</span></Link>
      <Link to="/profile">◉ <span>Профиль</span></Link>
      {user.role === 'admin' && <><Link to="/admin/users">⚙ <span>Пользователи</span></Link><Link to="/admin/games">🎄 <span>Все игры</span></Link></>}
    </nav>
    <Link className="sidebar-create" to="/create-game">＋ Создать игру</Link>
    <div className="sidebar-bottom"><button className="nav-button" type="button" onClick={onLogout}>Выйти из аккаунта</button></div>
  </aside>;
}

function Dashboard({ user }: { user: User }) {
  const [games, setGames] = useState<Game[] | null>(null);
  const [error, setError] = useState('');
  const [retry, setRetry] = useState(0);
  useEffect(() => {
    const controller = new AbortController();
    setGames(null);
    setError('');
    api<{ games: Game[] }>('/games', { signal: controller.signal })
      .then((result) => setGames(result.games))
      .catch((reason: unknown) => { if (!controller.signal.aborted) setError(errorMessage(reason)); });
    return () => controller.abort();
  }, [retry]);

  return <>
    <header className="hero">
      <div className="hero-copy"><p className="eyebrow">НОВОГОДНЯЯ ИГРА</p><h1>Подарки уже<br />ждут своего Санту</h1><p>Соберите друзей, заполните пожелания и проведите жеребьёвку.</p><Link className="button button-light" to="/create-game">Создать игру</Link></div>
      <div className="hero-snow" aria-hidden="true">❄　✦　❄</div>
    </header>
    <div className="page-heading"><div><p className="eyebrow">ВАШИ ИГРЫ</p><h2>Привет, {user.firstName || 'Санта'}!</h2></div><Link className="button button-primary" to="/create-game">＋ Новая игра</Link></div>
    {games === null && !error && <Loading label="Загружаем список игр…" />}
    {error && <><Notice error>{error}</Notice><Button className="button-outline" onClick={() => setRetry((value) => value + 1)}>Повторить</Button></>}
    {games?.length === 0 && <EmptyState title="Пока нет игр">Создайте игру или откройте приглашение от друга.</EmptyState>}
    {!!games?.length && <div className="game-list">{games.map((game) => <article className="game-card" key={game.id}>
      <div className="game-icon" aria-hidden="true">🎄</div>
      <div className="game-info"><h3><Link to={`/games/${encodeURIComponent(game.id)}`}>{game.name}</Link></h3><p>{game.memberCount ?? '—'} участника · {game.state === 'drawn' ? 'жеребьёвка проведена' : 'собираем друзей'}</p></div>
      <span className={`badge ${game.state === 'drawn' ? 'badge-ready' : 'badge-wait'}`}>{game.state === 'drawn' ? 'Результат готов' : game.myReady ? 'Вы готовы' : 'Завершите подготовку'}</span>
      <Link className="arrow-link" to={`/games/${encodeURIComponent(game.id)}`}>Открыть игру <span aria-hidden="true">→</span></Link>
    </article>)}</div>}
  </>;
}

function CreateGame({ csrfToken }: { csrfToken: string }) {
  const navigate = useContext(NavigationContext);
  const [error, setError] = useState('');
  const [busy, setBusy] = useState(false);
  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault(); setBusy(true); setError('');
    const name = String(new FormData(event.currentTarget).get('name') || '').trim();
    try {
      const result = await api<{ game: Game }>('/games', { method: 'POST', csrfToken, body: { name } });
      navigate(`/games/${encodeURIComponent(result.game.id)}`);
    } catch (reason) { setError(errorMessage(reason)); } finally { setBusy(false); }
  }
  return <section className="content-narrow">
    <Link className="back-link" to="/">← Мои игры</Link><p className="eyebrow">НОВАЯ ИГРА</p><h1>Создать игру</h1>
    <p className="lead">Задайте название, затем пригласите друзей.</p>
    <form className="form-card form-stack" onSubmit={submit}>
      <label htmlFor="game-name">Название игры</label><input id="game-name" name="name" maxLength={120} placeholder="Например, Тёплый декабрь" required />
      <p className="field-hint">Это название увидят приглашённые участники.</p><Notice>Вы автоматически станете первым участником игры.</Notice>
      {error && <Notice error>{error}</Notice>}
      <div className="form-actions"><Link className="button button-outline" to="/">Отмена</Link><Button className="button-primary" type="submit" disabled={busy}>{busy ? 'Создаём…' : 'Создать игру'}</Button></div>
    </form>
  </section>;
}

function GamePage({ gameId, section, csrfToken }: { gameId: string; section: string; csrfToken: string }) {
  const navigate = useContext(NavigationContext);
  const root = `/games/${encodeURIComponent(gameId)}`;
  const [game, setGame] = useState<Game | null>(null);
  const [error, setError] = useState('');
  const [retry, setRetry] = useState(0);
  useEffect(() => {
    const controller = new AbortController();
    setGame(null); setError('');
    api<{ game: Pick<Game, 'id' | 'name' | 'state'>; memberCount: number; myReady: boolean; myWishlistConfirmed: boolean; isCreator: boolean; hasActiveInvite: boolean }>(`/games/${encodeURIComponent(gameId)}`, { signal: controller.signal })
      .then(({ game: details, ...summary }) => setGame({ ...details, ...summary }))
      .catch((reason: unknown) => { if (!controller.signal.aborted) setError(errorMessage(reason)); });
    return () => controller.abort();
  }, [gameId, retry]);

  useEffect(() => {
    if (game && game.state === 'preparing' && !game.myWishlistConfirmed && section !== 'wishlist') {
      navigate(`${root}/wishlist`, true);
    }
  }, [game, section, root, navigate]);

  async function wishlistSaved() {
    if (game) setGame({ ...game, myWishlistConfirmed: true });
    navigate(root, true);
    try {
      const result = await api<{ game: Pick<Game, 'id' | 'name' | 'state'>; memberCount: number; myReady: boolean; myWishlistConfirmed: boolean; isCreator: boolean; hasActiveInvite: boolean }>(`/games/${encodeURIComponent(gameId)}`);
      setGame({ ...result.game, memberCount: result.memberCount, myReady: result.myReady, myWishlistConfirmed: result.myWishlistConfirmed, isCreator: result.isCreator, hasActiveInvite: result.hasActiveInvite });
    } catch { /* A confirmed save is enough to unlock the game even if a later refresh fails. */ }
  }

  if (!game && !error) return <Loading label="Загружаем игру…" />;
  if (error) return <section className="content-narrow"><Notice error>{error}</Notice><Button className="button-outline" onClick={() => setRetry((value) => value + 1)}>Повторить</Button></section>;
  if (!game) return null;
  const creator = game.isCreator === true;
  const needsWishlist = game.state === 'preparing' && !game.myWishlistConfirmed;
  if (needsWishlist && section !== 'wishlist') return <Loading label="Сначала заполните и сохраните вишлист…" />;

  return <>
    <header className="hero hero-compact"><div><p className="eyebrow">МОЯ ИГРА</p><h1>{game.name}</h1><p>{game.state === 'drawn' ? 'Жеребьёвка уже проведена.' : 'Пригласите друзей и следите за готовностью участников.'}</p></div><div className="hero-actions">{!needsWishlist && <Link className="button button-light" to={`${root}/wishlist`}>Мой вишлист</Link>}{!needsWishlist && game.state === 'drawn' && <Link className="button button-light" to={`${root}/assignment`}>Мой получатель</Link>}</div></header>
    <nav className="game-tabs" aria-label="Разделы игры">
      {needsWishlist ? <Link to={`${root}/wishlist`} aria-current="page">Мой вишлист</Link> : <>
        <Link to={root} aria-current={!section ? 'page' : undefined}>Обзор</Link>
        <Link to={`${root}/wishlist`} aria-current={section === 'wishlist' ? 'page' : undefined}>Мой вишлист</Link>
        <Link to={`${root}/participants`} aria-current={section === 'participants' ? 'page' : undefined}>Участники</Link>
        {game.state === 'drawn' && <Link to={`${root}/assignment`} aria-current={section === 'assignment' ? 'page' : undefined}>Я дарю</Link>}
      </>}
    </nav>
    {section === 'wishlist' && <WishlistPage game={game} csrfToken={csrfToken} onSaved={wishlistSaved} />}
    {section === 'participants' && <ParticipantsPage game={game} csrfToken={csrfToken} onDraw={() => { setGame({ ...game, state: 'drawn' }); navigate(root); }} />}
    {section === 'assignment' && (game.state === 'drawn' ? <AssignmentPage game={game} /> : <Notice>Результат появится после жеребьёвки.</Notice>)}
    {!section && <>
      <div className="page-heading"><div><p className="eyebrow">{game.state === 'drawn' ? 'ИТОГИ' : 'ПОДГОТОВКА'}</p><h2>{game.state === 'drawn' ? 'Жеребьёвка завершена' : 'Ждём жеребьёвку'}</h2></div><span className={`badge ${game.myReady ? 'badge-ready' : 'badge-wait'}`}>{game.myReady ? 'Вы готовы к жеребьёвке' : game.myWishlistConfirmed ? 'Заполните профиль' : 'Заполните вишлист'}</span></div>
      <div className="summary-grid"><article className="summary-card"><span aria-hidden="true">👥</span><strong>{game.memberCount ?? '—'}</strong><p>участников</p></article><article className="summary-card"><span aria-hidden="true">♡</span><strong>{game.myReady ? '✓' : '…'}</strong><p>ваша готовность</p></article><article className="summary-card"><span aria-hidden="true">🎁</span><strong>{game.state === 'drawn' ? 'Готово' : 'Ожидание'}</strong><p>статус жеребьёвки</p></article></div>
      <div className="panel"><div className="panel-heading"><div><h2>Ваши пожелания</h2><p>Организатор увидит готовность, но не содержимое вишлиста.</p></div><Link className="button button-primary" to={`${root}/wishlist`}>{game.myWishlistConfirmed ? 'Изменить вишлист' : 'Заполнить вишлист'}</Link></div></div>
      {!game.myReady && game.myWishlistConfirmed && <Notice>Вишлист сохранён. Чтобы стать готовым к жеребьёвке, заполните профиль. <Link className="text-link" to="/profile">Открыть профиль</Link></Notice>}
      {creator && game.state === 'preparing' && <div className="panel"><div className="panel-heading"><div><h2>Управление игрой</h2><p>Проверьте состав и готовность друзей перед жеребьёвкой.</p></div><Link className="button button-outline" to={`${root}/participants`}>Участники и настройки</Link></div></div>}
      {game.state === 'drawn' && <div className="panel success-panel"><span className="badge badge-ready">Жеребьёвка проведена</span><h2>Ваш получатель уже назначен</h2><p>Посмотрите его профиль и вишлист на личной странице.</p><Link className="button button-primary" to={`${root}/assignment`}>К моему получателю</Link></div>}
    </>}
  </>;
}

function WishlistPage({ game, csrfToken, onSaved }: { game: Game; csrfToken: string; onSaved: () => void }) {
  const [wishlist, setWishlist] = useState<Wishlist | null>(null);
  const [wants, setWants] = useState('');
  const [avoids, setAvoids] = useState('');
  const [confirmEmpty, setConfirmEmpty] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const [success, setSuccess] = useState('');
  const [retry, setRetry] = useState(0);
  useEffect(() => {
    const controller = new AbortController();
    setWishlist(null); setError('');
    api<Wishlist>(`/games/${encodeURIComponent(game.id)}/wishlist/me`, { signal: controller.signal })
      .then((result) => { setWishlist(result); setWants(result.wants); setAvoids(result.avoids); setConfirmEmpty(result.confirmed && !result.wants.trim() && !result.avoids.trim()); })
      .catch((reason: unknown) => { if (!controller.signal.aborted) setError(errorMessage(reason)); });
    return () => controller.abort();
  }, [game.id, retry]);
  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault(); setBusy(true); setError(''); setSuccess('');
    try {
      const result = await api<Wishlist>(`/games/${encodeURIComponent(game.id)}/wishlist/me`, { method: 'PUT', csrfToken, body: { wants: wants.trim(), avoids: avoids.trim(), confirmed: true } });
      if (!result.confirmed) { setError('Вишлист не подтверждён. Проверьте его и попробуйте сохранить ещё раз.'); return; }
      setWishlist(result); setConfirmEmpty(!result.wants.trim() && !result.avoids.trim()); setSuccess('Вишлист сохранён.'); onSaved();
    } catch (reason) { setError(errorMessage(reason)); } finally { setBusy(false); }
  }
  const empty = !wants.trim() && !avoids.trim();
  return <section className="content-narrow"><p className="eyebrow">ВАШИ ПОЖЕЛАНИЯ</p><h2>Что подарить?</h2><p className="lead">Опишите то, что вам понравится, и то, что точно не хочется получить.</p>
    {wishlist === null && !error && <Loading label="Загружаем вишлист…" />}
    {error && !wishlist && <Notice error>{error}</Notice>}
    {error && !wishlist && <Button className="button-outline" onClick={() => setRetry((value) => value + 1)}>Повторить загрузку</Button>}
    {wishlist && <form className="form-card form-stack" onSubmit={submit}>
      <label htmlFor="wants">Что вы хотите получить</label><textarea id="wants" value={wants} onChange={(event) => setWants(event.target.value)} maxLength={5000} placeholder="Например: настольная игра, тёплые носки, чай…" />
      <label htmlFor="avoids">Что точно не хочется получить</label><textarea id="avoids" value={avoids} onChange={(event) => setAvoids(event.target.value)} maxLength={5000} placeholder="Например: сладости, косметику, вещи с сильным запахом…" />
      {empty && <label className="check-row"><input type="checkbox" checked={confirmEmpty} onChange={(event) => setConfirmEmpty(event.target.checked)} required />У меня нет пожеланий, можно провести жеребьёвку с пустым вишлистом.</label>}
      {!empty && <p className="field-hint">После сохранения вишлиста организатор увидит только вашу готовность.</p>}
      {error && wishlist && <Notice error>{error}</Notice>}{success && <Notice>{success}</Notice>}
      <Button className="button-primary" type="submit" disabled={busy || (empty && !confirmEmpty)}>{busy ? 'Сохраняем…' : 'Сохранить вишлист'}</Button>
    </form>}
  </section>;
}

function ParticipantPicker({ label, participants, value, excludedId, onChange }: { label: string; participants: Participant[]; value: string; excludedId: string; onChange: (id: string) => void }) {
  const [open, setOpen] = useState(false);
  const pickerRef = useRef<HTMLDetailsElement>(null);
  const selected = participants.find((person) => person.id === value);
  const closeIfFocusLeaves = (event: React.FocusEvent) => {
    if (!pickerRef.current?.contains(event.relatedTarget as Node | null)) {
      if (pickerRef.current) pickerRef.current.open = false;
      setOpen(false);
    }
  };
  useEffect(() => {
    if (!open) return;
    const closeWhenFocusLeaves = (event: FocusEvent) => {
      const nextTarget = event.relatedTarget;
      if (!(nextTarget instanceof Node) || !pickerRef.current?.contains(nextTarget)) {
        if (pickerRef.current) pickerRef.current.open = false;
        setOpen(false);
      }
    };
    document.addEventListener('focusout', closeWhenFocusLeaves);
    return () => document.removeEventListener('focusout', closeWhenFocusLeaves);
  }, [open]);
  return <details ref={pickerRef} className="participant-picker" open={open} onToggle={(event) => setOpen(event.currentTarget.open)}>
    <summary className="participant-picker-trigger" aria-label={label} aria-haspopup="listbox" aria-expanded={open} onBlur={closeIfFocusLeaves}>
      {selected ? <><img src={selected.avatarUrl} alt="" /><span>{selected.firstName} {selected.lastName}</span></> : <span className="participant-picker-placeholder">Выберите участника</span>}
      <span className="participant-picker-chevron" aria-hidden="true">⌄</span>
    </summary>
    <div className="participant-picker-options" role="listbox" aria-label={label} onBlur={closeIfFocusLeaves}>
      {participants.map((person) => <button type="button" role="option" aria-selected={person.id === value} key={person.id} disabled={person.id === excludedId} onClick={() => { onChange(person.id); setOpen(false); }}>
        <img src={person.avatarUrl} alt="" /><span>{person.firstName} {person.lastName}</span>{person.id === value && <span aria-hidden="true">✓</span>}
      </button>)}
    </div>
  </details>;
}

function ParticipantsPage({ game, csrfToken, onDraw }: { game: Game; csrfToken: string; onDraw: () => void }) {
  const navigate = useContext(NavigationContext);
  const canManage = game.isCreator === true && game.state === 'preparing';
  const [participants, setParticipants] = useState<Participant[] | null>(null);
  const [pairs, setPairs] = useState<Exclusion[]>([]);
  const [exclusionsLoaded, setExclusionsLoaded] = useState(false);
  const [busy, setBusy] = useState(false);
  const [drawBusy, setDrawBusy] = useState(false);
  const [inviteBusy, setInviteBusy] = useState(false);
  const [inviteUrl, setInviteUrl] = useState('');
  const [inviteActive, setInviteActive] = useState(game.hasActiveInvite === true);
  const [error, setError] = useState('');
  const [notice, setNotice] = useState('');
  const [retry, setRetry] = useState(0);
  useEffect(() => {
    const controller = new AbortController();
    setParticipants(null); setError('');
    setExclusionsLoaded(false); setPairs([]);
    api<{ participants: Participant[] }>(`/games/${encodeURIComponent(game.id)}/participants`, { signal: controller.signal })
      .then((roster) => setParticipants(roster.participants))
      .catch((reason: unknown) => { if (!controller.signal.aborted) setError(errorMessage(reason)); });
    if (canManage) {
      api<{ pairs: Exclusion[] }>(`/games/${encodeURIComponent(game.id)}/exclusions`, { signal: controller.signal })
        .then((current) => { setPairs(current.pairs); setExclusionsLoaded(true); })
        .catch((reason: unknown) => { if (!controller.signal.aborted) setError(errorMessage(reason)); });
    }
    return () => controller.abort();
  }, [game.id, retry, canManage]);

  const pairKey = (a: string, b: string) => [a, b].sort().join('::');
  function updatePair(index: number, side: 'participantAId' | 'participantBId', value: string) {
    setPairs((current) => current.map((pair, row) => row === index ? { ...pair, [side]: value } : pair));
  }
  async function changeMembership(participantId?: string) {
    if (!window.confirm(participantId ? 'Удалить участника из игры?' : 'Выйти из игры?')) return;
    setBusy(true); setError('');
    try {
      await api<void>(participantId ? `/games/${encodeURIComponent(game.id)}/participants/${encodeURIComponent(participantId)}` : `/games/${encodeURIComponent(game.id)}/participants/me`, { method: 'DELETE', csrfToken });
      if (!participantId) navigate('/');
      else setRetry((value) => value + 1);
    } catch (reason) { setError(errorMessage(reason)); } finally { setBusy(false); }
  }
  async function savePairs() {
    setBusy(true); setError(''); setNotice('');
    try {
      const validPairs = pairs.filter((pair) => pair.participantAId && pair.participantBId && pair.participantAId !== pair.participantBId).filter((pair, index, all) => all.findIndex((other) => pairKey(other.participantAId, other.participantBId) === pairKey(pair.participantAId, pair.participantBId)) === index);
      await api<void>(`/games/${encodeURIComponent(game.id)}/exclusions`, { method: 'PUT', csrfToken, body: { pairs: validPairs } });
      setPairs(validPairs);
      setNotice('Исключения сохранены и действуют в обе стороны.');
    } catch (reason) { setError(errorMessage(reason)); } finally { setBusy(false); }
  }
  async function issueInvite() {
    setInviteBusy(true); setError(''); setNotice('');
    try {
      const result = await api<{ url: string }>(`/games/${encodeURIComponent(game.id)}/invites`, { method: 'POST', csrfToken, body: {} });
      setInviteUrl(result.url); setInviteActive(true); setNotice('Новая ссылка готова. Предыдущая ссылка, если она была, больше не действует.');
    } catch (reason) { setError(errorMessage(reason)); } finally { setInviteBusy(false); }
  }
  async function revokeInvite() {
    setInviteBusy(true); setError(''); setNotice('');
    try {
      await api<void>(`/games/${encodeURIComponent(game.id)}/invites/active`, { method: 'DELETE', csrfToken });
      setInviteUrl(''); setInviteActive(false); setNotice('Ссылка-приглашение отозвана.');
    } catch (reason) { setError(errorMessage(reason)); } finally { setInviteBusy(false); }
  }
  async function copyInvite() {
    try { await navigator.clipboard.writeText(inviteUrl); setNotice('Ссылка скопирована.'); }
    catch { setNotice('Не удалось скопировать автоматически. Выделите ссылку и скопируйте её вручную.'); }
  }
  async function draw() {
    setDrawBusy(true); setError(''); setNotice('');
    try { await api<{ game: Game }>(`/games/${encodeURIComponent(game.id)}/draw`, { method: 'POST', csrfToken, body: {} }); onDraw(); }
    catch (reason) { setError(errorMessage(reason)); }
    finally { setDrawBusy(false); }
  }

  return <>
    {canManage && <section className="panel">
      <div className="panel-heading"><div><h2>Пригласить друзей</h2><p>Ссылка доступна для нескольких участников до отзыва или жеребьёвки.</p></div><Button className="button-primary" onClick={issueInvite} disabled={inviteBusy}>{inviteBusy ? 'Готовим…' : inviteUrl ? 'Выпустить новую ссылку' : 'Создать ссылку'}</Button></div>
      {inviteUrl && <div className="invite-url-row"><label className="sr-only" htmlFor="invite-url">Ссылка-приглашение</label><input id="invite-url" value={inviteUrl} readOnly /><Button className="button-outline" onClick={copyInvite}>Скопировать</Button></div>}
      {inviteActive && !inviteUrl && <p className="field-hint">Активная ссылка уже выпущена, но повторно не показывается. Выпуск новой ссылки отменит прежнюю.</p>}
      {inviteActive && <Button className="button-outline revoke-button" onClick={revokeInvite} disabled={inviteBusy}>Отозвать ссылку</Button>}
    </section>}
    <section className="panel">
      <div className="panel-heading"><div><h2>Участники</h2><p>Состав игры виден всем. Вишлисты здесь не показываются.</p></div>{participants && <span className="badge badge-neutral">{participants.filter((person) => person.ready).length} из {participants.length} готовы</span>}</div>
      {participants === null && !error && <Loading label="Загружаем участников…" />}
      {participants?.length === 0 && <EmptyState title="Пока никто не присоединился">Поделитесь ссылкой-приглашением с друзьями.</EmptyState>}
      {!!participants?.length && <ul className="participant-list">{participants.map((person) => <li key={person.id}><img src={person.avatarUrl} alt="" /><span><strong>{person.firstName || ''} {person.lastName || ''}</strong><small>{person.ready ? 'Профиль и вишлист заполнены' : 'Ожидаем профиль и вишлист'}</small></span><span className={`badge ${person.ready ? 'badge-ready' : 'badge-wait'}`}>{person.ready ? 'Готов' : 'Ожидает'}</span>{canManage && !person.isMe && <Button className="button-outline" onClick={() => changeMembership(person.id)} disabled={busy}>Выгнать</Button>}</li>)}</ul>}
      {!game.isCreator && game.state === 'preparing' && <Button className="button-outline" onClick={() => changeMembership()} disabled={busy}>Выйти из игры</Button>}
    </section>
    {canManage && !!participants?.length && <section className="panel" id="manage">
      <div className="panel-heading"><div><h2>Взаимные исключения</h2><p>Отметьте пары, которые не должны дарить друг другу. Правило сработает в обе стороны.</p></div></div>
      {!exclusionsLoaded && !error && <Loading label="Загружаем исключения…" />}
      {exclusionsLoaded && participants.length < 2 ? <p className="muted">Добавьте ещё одного участника, чтобы настроить пары.</p> : exclusionsLoaded && <div className="pair-grid">{pairs.map((pair, index) => <div className="pair-option" key={index}>
        <ParticipantPicker label={`Первый участник, исключение ${index + 1}`} participants={participants} value={pair.participantAId} excludedId={pair.participantBId} onChange={(id) => updatePair(index, 'participantAId', id)} />
        <span className="two-way" aria-label="взаимно">↔</span>
        <ParticipantPicker label={`Второй участник, исключение ${index + 1}`} participants={participants} value={pair.participantBId} excludedId={pair.participantAId} onChange={(id) => updatePair(index, 'participantBId', id)} />
        <Button className="button-outline" onClick={() => setPairs((current) => current.filter((_, row) => row !== index))}>Удалить</Button>
      </div>)}<Button className="button-outline" onClick={() => setPairs((current) => [...current, { participantAId: '', participantBId: '' }])}>Добавить исключение</Button></div>}
      {exclusionsLoaded && participants.length > 1 && <Button className="button-outline" onClick={savePairs} disabled={busy}>{busy ? 'Сохраняем…' : 'Сохранить исключения'}</Button>}
    </section>}
    {canManage && <section className="panel draw-block"><div><h2>Провести жеребьёвку</h2><p>После старта состав и пожелания будут закрыты для изменений.</p></div><Button className="button-primary" onClick={draw} disabled={drawBusy || !participants || participants.length < 2 || participants.some((person) => !person.ready)}>{drawBusy ? 'Проводим…' : 'Начать жеребьёвку'}</Button></section>}
    {notice && <Notice>{notice}</Notice>}{error && <Notice error>{error}</Notice>}
    {error && <Button className="button-outline" onClick={() => setRetry((value) => value + 1)}>Повторить загрузку</Button>}
  </>;
}

function AssignmentPage({ game }: { game: Game }) {
  const [assignment, setAssignment] = useState<{ recipient: Participant; wishlist: Pick<Wishlist, 'wants' | 'avoids'> } | null>(null);
  const [error, setError] = useState('');
  useEffect(() => {
    const controller = new AbortController();
    api<{ recipient: Participant; wishlist: Pick<Wishlist, 'wants' | 'avoids'> }>(`/games/${encodeURIComponent(game.id)}/assignment/me`, { signal: controller.signal })
      .then(setAssignment).catch((reason: unknown) => { if (!controller.signal.aborted) setError(errorMessage(reason)); });
    return () => controller.abort();
  }, [game.id]);
  if (!assignment && !error) return <Loading label="Открываем ваш результат…" />;
  if (error) return <Notice error>{error}</Notice>;
  if (!assignment) return null;
  return <section className="assignment-wrap">
    <div className="result-banner"><p className="eyebrow">ВАШ ТАЙНЫЙ ПОЛУЧАТЕЛЬ</p><h2>Вы дарите подарок</h2><p>Это видите только вы.</p></div>
    <article className="recipient-card"><div className="recipient-profile"><img src={assignment.recipient.avatarUrl} alt="" /><div><h2>{assignment.recipient.firstName || ''} {assignment.recipient.lastName || ''}</h2><p>Участник игры «{game.name}»</p></div></div>
      <div className="wishlist-detail"><h3>Что хочется получить</h3><p>{assignment.wishlist.wants || 'Участник оставил это поле пустым.'}</p><h3>Что точно не хочется</h3><p>{assignment.wishlist.avoids || 'Участник ничего не указал.'}</p></div>
    </article>
  </section>;
}

function ProfilePage({ user, csrfToken, onUserChange, onCsrfChange }: { user: User; csrfToken: string; onUserChange: (user: User) => void; onCsrfChange: (token: string) => void }) {
  const [profile, setProfile] = useState(user);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const [notice, setNotice] = useState('');
  const [retry, setRetry] = useState(0);
  const [passwordBusy, setPasswordBusy] = useState(false);
  const [passwordMessage, setPasswordMessage] = useState('');
  const [passwordError, setPasswordError] = useState('');
  useEffect(() => {
    const controller = new AbortController();
    api<{ user: User }>('/profile', { signal: controller.signal })
      .then((result) => { setProfile(result.user); onUserChange(result.user); })
      .catch((reason: unknown) => { if (!controller.signal.aborted) setError(errorMessage(reason)); });
    return () => controller.abort();
  }, [retry]);

  async function saveProfile(event: FormEvent<HTMLFormElement>) {
    event.preventDefault(); setBusy(true); setError(''); setNotice('');
    const data = new FormData(event.currentTarget);
    try {
      const result = await api<{ user: User }>('/profile', { method: 'PATCH', csrfToken, body: {
        firstName: data.get('firstName'), lastName: data.get('lastName'), gender: data.get('gender'), birthDate: data.get('birthDate'),
      } });
      setProfile(result.user); onUserChange(result.user); setNotice('Профиль сохранён.');
    } catch (reason) { setError(errorMessage(reason)); } finally { setBusy(false); }
  }
  async function chooseAvatar(avatarId: string) {
    setError(''); setNotice('');
    try {
      const result = await api<{ user: User }>('/profile/avatar/preset', { method: 'PUT', csrfToken, body: { avatarId } });
      setProfile(result.user); onUserChange(result.user); setNotice('Аватар обновлён.');
    } catch (reason) { setError(errorMessage(reason)); }
  }
  async function uploadPhoto(event: FormEvent<HTMLInputElement>) {
    const input = event.currentTarget;
    const file = input.files?.[0];
    if (!file) return;
    if (file.size > 5 * 1024 * 1024) { setError('Файл должен быть не больше 5 МБ.'); return; }
    if (!['image/jpeg', 'image/png', 'image/webp'].includes(file.type)) { setError('Выберите изображение JPEG, PNG или WebP.'); return; }
    const form = new FormData(); form.append('photo', file);
    setBusy(true); setError(''); setNotice('');
    try {
      const result = await api<{ user: User }>('/profile/avatar', { method: 'POST', csrfToken, body: form });
      setProfile(result.user); onUserChange(result.user); setNotice('Фотография обновлена.');
    } catch (reason) { setError(errorMessage(reason)); } finally { setBusy(false); input.value = ''; }
  }
  async function changePassword(event: FormEvent<HTMLFormElement>) {
    event.preventDefault(); setPasswordBusy(true); setPasswordError(''); setPasswordMessage('');
    const form = event.currentTarget;
    const data = new FormData(event.currentTarget);
    const validation = passwordValidationMessage(data.get('newPassword'));
    if (validation) { setPasswordError(validation); setPasswordBusy(false); return; }
    try {
      const body: { currentPassword?: string; newPassword: string } = { newPassword: String(data.get('newPassword') || '') };
      if (profile.hasPassword) body.currentPassword = String(data.get('currentPassword') || '');
      await api<void>('/auth/password', { method: 'POST', csrfToken, body });
      const session = await api<Session>('/auth/session');
      if (session.csrfToken) onCsrfChange(session.csrfToken);
      if (session.user) { onUserChange(session.user); setProfile(session.user); }
      form.reset(); setPasswordMessage('Пароль изменён.');
    } catch (reason) { setPasswordError(errorMessage(reason)); } finally { setPasswordBusy(false); }
  }

  return <>
    <div className="page-heading"><div><p className="eyebrow">ВАШ АККАУНТ</p><h1>Профиль</h1></div></div>
    <div className="profile-layout">
      <section className="panel avatar-panel"><div className="profile-avatar"><img src={profile.avatarUrl} alt={`Фото профиля: ${profile.firstName || ''} ${profile.lastName || ''}`} /></div><h2 className="center">{profile.firstName || ''} {profile.lastName || ''}</h2><p className="center muted">{profile.email}</p>
        <fieldset className="avatar-picker"><legend>Новогодние аватары</legend><div className="avatar-grid">{avatarIds.map((avatarId) => <label key={avatarId}><input type="radio" name="avatar" value={avatarId} checked={profile.avatarUrl.includes(avatarId)} onChange={() => chooseAvatar(avatarId)} /><img src={`/avatars/${avatarId}.png`} alt={`Аватар ${avatarId.startsWith('male') ? 'мужской' : 'женский'} ${avatarId.slice(-2)}`} /><span>{avatarId.startsWith('male') ? 'Мужской' : 'Женский'} {avatarId.slice(-2)}</span></label>)}</div></fieldset>
        <label className="button button-outline upload-button" htmlFor="profile-photo">Загрузить свою фотографию</label><input className="file-input" id="profile-photo" type="file" accept="image/jpeg,image/png,image/webp" onChange={uploadPhoto} disabled={busy} /><p className="field-hint">JPEG, PNG или WebP, до 5 МБ.</p>
      </section>
      <div>
        <form className="panel form-stack" onSubmit={saveProfile}><h2>О себе</h2>
          <div className="two-col form-grid"><div><label htmlFor="profile-first">Имя</label><input id="profile-first" name="firstName" value={profile.firstName ?? ''} onChange={(event) => setProfile({ ...profile, firstName: event.target.value })} maxLength={100} required /></div><div><label htmlFor="profile-last">Фамилия</label><input id="profile-last" name="lastName" value={profile.lastName ?? ''} onChange={(event) => setProfile({ ...profile, lastName: event.target.value })} maxLength={100} required /></div>
            <div><label htmlFor="profile-gender">Пол</label><select id="profile-gender" name="gender" value={profile.gender ?? 'unspecified'} onChange={(event) => setProfile({ ...profile, gender: event.target.value as User['gender'] })} required><option value="male">Мужской</option><option value="female">Женский</option><option value="unspecified">Не указывать</option></select></div><div><label htmlFor="profile-birth">Дата рождения</label><input id="profile-birth" name="birthDate" type="date" value={profile.birthDate ?? ''} onChange={(event) => setProfile({ ...profile, birthDate: event.target.value })} max={new Date().toISOString().slice(0, 10)} required /></div>
          </div><p className="field-hint">Email: {profile.email}</p>
          {error && <Notice error>{error}</Notice>}{notice && <Notice>{notice}</Notice>}
          <Button className="button-primary" type="submit" disabled={busy}>{busy ? 'Сохраняем…' : 'Сохранить профиль'}</Button>
        </form>
        {error && <Button className="button-outline" onClick={() => setRetry((value) => value + 1)}>Повторить загрузку профиля</Button>}
        <form className="panel form-stack" onSubmit={changePassword}><h2>{profile.hasPassword ? 'Сменить пароль' : 'Задать пароль'}</h2>{profile.hasPassword && <><label htmlFor="current-password">Текущий пароль</label><input id="current-password" name="currentPassword" type="password" autoComplete="current-password" required /></>}<label htmlFor="new-password">{profile.hasPassword ? 'Новый пароль' : 'Пароль'}</label><input id="new-password" name="newPassword" type="password" autoComplete="new-password" minLength={6} required /><p className="field-hint">Не менее 6 символов.</p>{passwordError && <Notice error>{passwordError}</Notice>}{passwordMessage && <Notice>{passwordMessage}</Notice>}<Button className="button-outline" type="submit" disabled={passwordBusy}>{passwordBusy ? 'Сохраняем…' : profile.hasPassword ? 'Изменить пароль' : 'Задать пароль'}</Button></form>
      </div>
    </div>
  </>;
}

function InvitePage({ token, user, csrfToken, onJoined, onDeclined }: { token: string; user: User | null; csrfToken: string; onJoined: (game: Pick<Game, 'id'>) => void; onDeclined: () => void }) {
  const [preview, setPreview] = useState<InvitePreview | null>(null);
  const [error, setError] = useState('');
  const [loading, setLoading] = useState(true);
  const [checkingMembership, setCheckingMembership] = useState(false);
  const [joining, setJoining] = useState(false);
  const [confirmed, setConfirmed] = useState(() => readConfirmedInvite()?.token === token);
  const [acceptRetry, setAcceptRetry] = useState(0);
  const membershipCheckPending = useRef(false);
  const acceptStarted = useRef(false);
  const returnTo = '/invite';

  useEffect(() => {
    const controller = new AbortController();
    setLoading(true); setPreview(null); setError('');
    if (!token) { setError('В ссылке нет токена. Откройте приглашение заново.'); setLoading(false); return () => controller.abort(); }
    api<InvitePreview>(`/invites/${encodeURIComponent(token)}`, { signal: controller.signal })
      .then((result) => { setPreview(result); setLoading(false); })
      .catch((reason: unknown) => { if (!controller.signal.aborted) { setError(errorMessage(reason)); setLoading(false); } });
    return () => controller.abort();
  }, [token]);

  useEffect(() => {
    if (!user || !preview) { membershipCheckPending.current = false; setCheckingMembership(false); return; }
    const controller = new AbortController();
    membershipCheckPending.current = true;
    setCheckingMembership(true);
    api<{ games: Game[] }>('/games', { signal: controller.signal })
      .then(({ games }) => {
        membershipCheckPending.current = false;
        if (games.some((game) => game.id === preview.game.id)) onJoined(preview.game);
        else setCheckingMembership(false);
      })
      .catch(() => { if (!controller.signal.aborted) { membershipCheckPending.current = false; setCheckingMembership(false); } });
    return () => controller.abort();
  }, [user, preview, onJoined]);

  useEffect(() => {
    if (!user || !preview || membershipCheckPending.current || checkingMembership || !confirmed || acceptStarted.current) return;
    acceptStarted.current = true; setJoining(true); setError('');
    api<{ game: Game }>(`/invites/${encodeURIComponent(token)}/accept`, { method: 'POST', csrfToken, body: {} })
      .then((result) => onJoined(result.game))
      .catch((reason: unknown) => { acceptStarted.current = false; setError(errorMessage(reason)); setJoining(false); });
  }, [user, preview, checkingMembership, confirmed, token, csrfToken, onJoined, acceptRetry]);

  function confirmJoin() {
    setError('');
    const saved = saveConfirmedInvite(token);
    if (!user && !saved) {
      setError('Не удалось сохранить подтверждение в этом браузере. Разрешите хранение данных сайта и попробуйте ещё раз.');
      return;
    }
    setConfirmed(true);
  }

  if (loading) return <div className="invite-page"><Loading label="Проверяем приглашение…" /></div>;
  if (error && !preview) return <div className="invite-page"><div className="invite-mark" aria-hidden="true">!</div><p className="eyebrow">ПРИГЛАШЕНИЕ</p><h1>Не получилось открыть ссылку</h1><Notice error>{error}</Notice><Link className="button button-outline" to="/">На главную</Link></div>;
  if (!preview) return <div className="invite-page"><Loading label="Подключаемся…" /></div>;
  if (checkingMembership) return <div className="invite-page"><Loading label="Открываем игру…" /></div>;
  if (joining) return <div className="invite-page"><Loading label="Добавляем вас в игру…" /></div>;

  return <div className="public-home invite-shell">
    <Link className="brand public-brand" to="/"><img className="brand-icon" src="/santa-icon.png" alt="" />Санта<span>✳</span></Link>
    <header className="hero"><div><p className="eyebrow">ВАС ПРИГЛАСИЛИ В ИГРУ</p><h1>«{preview.game.name}»</h1><p>Организатор ждёт вас в новогодней игре.</p></div><div className="hero-snow" aria-hidden="true">❄　✦　❄</div></header>
    <article className="invite-page"><div className="invite-mark" aria-hidden="true">🎄</div>
      {!confirmed ? <><p className="eyebrow">ПОДТВЕРДИТЕ ДЕЙСТВИЕ</p><h2>Хотите присоединиться к игре?</h2><p className="lead">Открытие ссылки не добавляет вас автоматически. Сначала подтвердите вступление.</p>
        <div className="invite-actions"><Button className="button-primary" onClick={confirmJoin}>Да, присоединиться</Button><Button className="button-outline" onClick={onDeclined}>Нет, не сейчас</Button></div>
      </> : user ? <><p className="eyebrow">ПОДТВЕРЖДЕНО</p><h2>Вступаем в игру</h2><p className="lead">Добавляем вас в «{preview.game.name}».</p>
        {error && <><Notice error>{error}</Notice><div className="invite-actions"><Button className="button-primary" onClick={() => setAcceptRetry((value) => value + 1)}>Повторить вступление</Button><Button className="button-outline" onClick={onDeclined}>Отказаться</Button></div></>}
      </> : <><p className="eyebrow">ПОДТВЕРЖДЕНИЕ СОХРАНЕНО</p><h2>Войдите, чтобы продолжить</h2><p className="lead">После входа или регистрации вы автоматически вступите в игру.</p>
        <div className="invite-actions"><Link className="button button-primary" to={authLink('login', returnTo)}>Войти</Link><Link className="button button-outline" to={authLink('register', returnTo)}>Создать аккаунт</Link></div>
        <div className="divider"><span>или через аккаунт</span></div><div className="provider-buttons"><a className="button button-outline" href={oauthHref('google', returnTo)}>Google</a><a className="button button-outline" href={oauthHref('yandex', returnTo)}>Яндекс</a></div>
        <Button className="button-outline button-wide" onClick={onDeclined}>Отказаться от приглашения</Button>
      </>}
      {error && !user && !confirmed && <Notice error>{error}</Notice>}
      <p className="field-hint">Состав участников и их вишлисты на приглашении не показываются.</p>
    </article>
  </div>;
}

function App() {
  const { location, navigate } = useLocationPath();
  const [user, setUser] = useState<User | null>(null);
  const [csrfToken, setCsrfToken] = useState('');
  const [sessionLoading, setSessionLoading] = useState(true);
  const [sessionError, setSessionError] = useState('');
  const path = location.split('?')[0] || '/';
  const isAdminPath = path === '/admin' || path.startsWith('/admin/');
  const params = new URLSearchParams(location.split('?')[1] || '');
  const [pendingInvite, setPendingInvite] = useState(() => {
    const routeToken = path.match(/^\/invite\/([^/]+)$/)?.[1];
    return routeToken ? decodePathToken(routeToken) : readConfirmedInvite()?.token || '';
  });
  const pathInvite = path.match(/^\/invite\/([^/]+)$/)?.[1];

  useEffect(() => {
    if (pathInvite) {
      setPendingInvite(decodePathToken(pathInvite));
      navigate('/invite', true);
    }
  }, [pathInvite, navigate]);

  useEffect(() => {
    const controller = new AbortController();
    api<Session>('/auth/session', { signal: controller.signal })
      .then((session) => { setUser(session.user); setCsrfToken(session.csrfToken || ''); setSessionError(''); })
      .catch((reason: unknown) => { if (!controller.signal.aborted) setSessionError(errorMessage(reason)); })
      .finally(() => { if (!controller.signal.aborted) setSessionLoading(false); });
    return () => controller.abort();
  }, []);

  const signOut = useCallback(async () => {
    try { await api<void>('/auth/logout', { method: 'POST', csrfToken }); }
    catch { /* Expired sessions can still be cleared by the browser session endpoint. */ }
    setUser(null); setCsrfToken(''); navigate('/login');
  }, [csrfToken, navigate]);
  const joined = useCallback((game: Pick<Game, 'id'>) => {
    clearConfirmedInvite(pendingInvite);
    setPendingInvite(''); navigate(`/games/${encodeURIComponent(game.id)}`);
  }, [navigate, pendingInvite]);
  const cancelInvite = useCallback(() => {
    clearConfirmedInvite(pendingInvite);
    setPendingInvite(''); navigate('/');
  }, [navigate, pendingInvite]);
  const afterAuth = useCallback((session: Session) => {
    setUser(session.user); setCsrfToken(session.csrfToken || ''); setSessionError('');
  }, []);

  const creatorRoute = path.match(/^\/games\/([^/]+)(?:\/(wishlist|participants|assignment))?$/);
  const isAuthPath = path === '/login' || path === '/register';
  const returnTo = safeReturnTo(params.get('returnTo'));
  const inviteUrlToken = pendingInvite || pathInvite || '';
  const hasConfirmedInvite = returnTo === '/invite' && readConfirmedInvite()?.token === pendingInvite && Boolean(pendingInvite);

  useEffect(() => {
    if (isAuthPath && user) navigate(returnTo, true);
  }, [isAuthPath, user, returnTo, navigate]);

  if (sessionLoading) return <main className="standalone"><Loading label="Проверяем сессию…" /></main>;
  if (sessionError && !user && !isAuthPath && !path.startsWith('/invite') && path !== '/reset-password') return <main className="standalone"><div className="content-narrow"><Notice error>{sessionError}</Notice><Button className="button-outline" onClick={() => window.location.reload()}>Повторить</Button></div></main>;

  let page: React.ReactNode;
  if (path === '/reset-password') page = <ResetPasswordPage onNavigate={navigate} />;
  else if (isAdminPath && user && user.role !== 'admin') page = <section className="content-narrow"><Notice error>У вас нет доступа к административной панели.</Notice><Link className="button button-outline" to="/">На главную</Link></section>;
  else if (isAdminPath && user) page = <AdminPage path={path} csrfToken={csrfToken} currentUserId={user.id} onNavigate={navigate} />;
  else if (isAuthPath) {
    if (user) page = <Loading label="Открываем игру…" />;
    else page = <AuthPage mode={path === '/register' ? 'register' : 'login'} returnTo={returnTo} onAuthenticated={afterAuth} hasConfirmedInvite={hasConfirmedInvite} onCancelInvite={cancelInvite} />;
  } else if (path === '/invite' || path.startsWith('/invite/')) page = <InvitePage key={inviteUrlToken} token={inviteUrlToken} user={user} csrfToken={csrfToken} onJoined={joined} onDeclined={cancelInvite} />;
  else if (!user && (path.startsWith('/games/') || path === '/profile' || path === '/create-game' || isAdminPath)) page = <AuthPage mode="login" returnTo={location} onAuthenticated={afterAuth} hasConfirmedInvite={false} onCancelInvite={cancelInvite} />;
  else if (path === '/profile' && user) page = <ProfilePage user={user} csrfToken={csrfToken} onUserChange={setUser} onCsrfChange={setCsrfToken} />;
  else if (path === '/create-game' && user) page = <CreateGame csrfToken={csrfToken} />;
  else if (creatorRoute && user) page = <GamePage gameId={decodeURIComponent(creatorRoute[1])} section={creatorRoute[2] || ''} csrfToken={csrfToken} />;
  else if (path === '/' && user) page = <Dashboard user={user} />;
  else if (path === '/' && !user) page = <section className="public-home"><Link className="brand public-brand" to="/"><img className="brand-icon" src="/santa-icon.png" alt="" />Санта<span>✳</span></Link><div className="hero"><div className="hero-copy"><p className="eyebrow">НОВОГОДНЯЯ ИГРА</p><h1>Подарки уже<br />ждут своего Санту</h1><p>Соберите друзей, заполните пожелания и проведите жеребьёвку.</p><div className="hero-actions"><Link className="button button-light" to="/register">Создать аккаунт</Link><Link className="button button-light" to="/login">Войти</Link></div></div><div className="hero-snow" aria-hidden="true">❄　✦　❄</div></div></section>;
  else page = <section className="content-narrow"><h1>Страница не найдена</h1><Link className="button button-primary" to="/">На главную</Link></section>;

  return <NavigationContext.Provider value={navigate}>
    <div className="app-shell">
      {user && <Sidebar user={user} onLogout={signOut} />}
      <main id="main-content" tabIndex={-1} className={user ? '' : 'standalone'}>
        <a className="skip-link" href="#main-content">К содержимому</a>
        {page}
      </main>
    </div>
  </NavigationContext.Provider>;
}

export default App;
