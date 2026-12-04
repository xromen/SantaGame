CREATE TABLE users (
    id UUID PRIMARY KEY,
    email TEXT NOT NULL CHECK (
        email = lower(btrim(email)) AND char_length(email) BETWEEN 3 AND 320
    ),
    email_verified_at TIMESTAMPTZ,
    first_name TEXT,
    last_name TEXT,
    gender TEXT CHECK (gender IN ('male', 'female', 'unspecified')),
    birth_date DATE,
    avatar_kind TEXT NOT NULL CHECK (avatar_kind IN ('preset', 'upload')),
    avatar_ref TEXT NOT NULL CHECK (char_length(avatar_ref) BETWEEN 1 AND 255),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CHECK (first_name IS NULL OR char_length(btrim(first_name)) BETWEEN 1 AND 100),
    CHECK (last_name IS NULL OR char_length(btrim(last_name)) BETWEEN 1 AND 100)
);

CREATE UNIQUE INDEX users_email_normalized_uq ON users (lower(btrim(email)));

CREATE TABLE password_credentials (
    user_id UUID PRIMARY KEY REFERENCES users (id),
    password_hash TEXT NOT NULL CHECK (char_length(password_hash) BETWEEN 1 AND 512),
    changed_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE oauth_identities (
    id UUID PRIMARY KEY,
    user_id UUID NOT NULL REFERENCES users (id),
    provider TEXT NOT NULL CHECK (provider IN ('google', 'yandex')),
    provider_subject TEXT NOT NULL CHECK (char_length(provider_subject) BETWEEN 1 AND 255),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (provider, provider_subject),
    UNIQUE (user_id, provider)
);

CREATE TABLE oauth_flows (
    id UUID PRIMARY KEY,
    state_hash BYTEA NOT NULL UNIQUE CHECK (octet_length(state_hash) = 32),
    provider TEXT NOT NULL CHECK (provider IN ('google', 'yandex')),
    pkce_verifier TEXT NOT NULL CHECK (
        char_length(pkce_verifier) BETWEEN 43 AND 128 AND
        pkce_verifier ~ '^[A-Za-z0-9._~-]{43,128}$'
    ),
    nonce TEXT,
    return_to TEXT NOT NULL CHECK (
        char_length(return_to) BETWEEN 1 AND 2048 AND
        left(return_to, 1) = '/' AND left(return_to, 2) <> '//'
    ),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    expires_at TIMESTAMPTZ NOT NULL DEFAULT (now() + INTERVAL '10 minutes'),
    CHECK (expires_at > created_at AND expires_at <= created_at + INTERVAL '10 minutes'),
    CHECK ((provider = 'google' AND nonce IS NOT NULL) OR
           (provider = 'yandex' AND nonce IS NULL)),
    CHECK (nonce IS NULL OR char_length(nonce) BETWEEN 1 AND 255)
);

CREATE INDEX oauth_flows_expiry_idx ON oauth_flows (expires_at);

CREATE TABLE user_sessions (
    id UUID PRIMARY KEY,
    user_id UUID NOT NULL REFERENCES users (id),
    token_hash BYTEA NOT NULL UNIQUE CHECK (octet_length(token_hash) = 32),
    csrf_token_hash BYTEA NOT NULL CHECK (octet_length(csrf_token_hash) = 32),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    expires_at TIMESTAMPTZ NOT NULL,
    revoked_at TIMESTAMPTZ,
    CHECK (expires_at > created_at)
);

CREATE INDEX user_sessions_user_idx ON user_sessions (user_id);
CREATE INDEX user_sessions_active_expiry_idx ON user_sessions (expires_at)
    WHERE revoked_at IS NULL;

CREATE TABLE auth_tokens (
    id UUID PRIMARY KEY,
    user_id UUID NOT NULL REFERENCES users (id),
    purpose TEXT NOT NULL CHECK (purpose IN ('password_reset')),
    token_hash BYTEA NOT NULL UNIQUE CHECK (octet_length(token_hash) = 32),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    expires_at TIMESTAMPTZ NOT NULL,
    used_at TIMESTAMPTZ,
    CHECK (expires_at > created_at)
);

CREATE INDEX auth_tokens_user_idx ON auth_tokens (user_id, expires_at);

CREATE TABLE games (
    id UUID PRIMARY KEY,
    creator_id UUID NOT NULL REFERENCES users (id),
    name TEXT NOT NULL CHECK (char_length(btrim(name)) BETWEEN 1 AND 120),
    state TEXT NOT NULL DEFAULT 'preparing' CHECK (state IN ('preparing', 'drawn')),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    drawn_at TIMESTAMPTZ,
    UNIQUE (id, creator_id),
    CHECK ((state = 'preparing' AND drawn_at IS NULL) OR
           (state = 'drawn' AND drawn_at IS NOT NULL))
);

CREATE TABLE game_members (
    game_id UUID NOT NULL REFERENCES games (id),
    user_id UUID NOT NULL REFERENCES users (id),
    joined_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (game_id, user_id)
);

CREATE INDEX game_members_user_idx ON game_members (user_id, game_id);

ALTER TABLE games
    ADD CONSTRAINT games_creator_membership_fk
    FOREIGN KEY (id, creator_id) REFERENCES game_members (game_id, user_id)
    DEFERRABLE INITIALLY DEFERRED;

CREATE TABLE game_invites (
    id UUID PRIMARY KEY,
    game_id UUID NOT NULL REFERENCES games (id),
    created_by UUID NOT NULL,
    token_hash BYTEA NOT NULL UNIQUE CHECK (octet_length(token_hash) = 32),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    revoked_at TIMESTAMPTZ,
    FOREIGN KEY (game_id, created_by) REFERENCES games (id, creator_id)
);

CREATE UNIQUE INDEX game_invites_one_active_per_game_uq ON game_invites (game_id)
    WHERE revoked_at IS NULL;

CREATE TABLE wishlists (
    game_id UUID NOT NULL,
    user_id UUID NOT NULL,
    wants TEXT NOT NULL DEFAULT '',
    avoids TEXT NOT NULL DEFAULT '',
    confirmed BOOLEAN NOT NULL DEFAULT false,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (game_id, user_id),
    FOREIGN KEY (game_id, user_id) REFERENCES game_members (game_id, user_id),
    CHECK (char_length(wants) <= 5000),
    CHECK (char_length(avoids) <= 5000)
);

CREATE TABLE game_exclusions (
    game_id UUID NOT NULL,
    participant_low_id UUID NOT NULL,
    participant_high_id UUID NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (game_id, participant_low_id, participant_high_id),
    CHECK (participant_low_id < participant_high_id),
    FOREIGN KEY (game_id, participant_low_id)
        REFERENCES game_members (game_id, user_id),
    FOREIGN KEY (game_id, participant_high_id)
        REFERENCES game_members (game_id, user_id)
);

CREATE TABLE assignments (
    game_id UUID NOT NULL,
    giver_id UUID NOT NULL,
    recipient_id UUID NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (game_id, giver_id),
    UNIQUE (game_id, recipient_id),
    CHECK (giver_id <> recipient_id),
    FOREIGN KEY (game_id, giver_id) REFERENCES game_members (game_id, user_id),
    FOREIGN KEY (game_id, recipient_id) REFERENCES game_members (game_id, user_id)
);

CREATE TABLE mail_outbox (
    id UUID PRIMARY KEY,
    kind TEXT NOT NULL CHECK (kind IN ('welcome', 'draw_result')),
    user_id UUID NOT NULL REFERENCES users (id),
    game_id UUID,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    available_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    attempts INTEGER NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    sent_at TIMESTAMPTZ,
    last_error_code TEXT CHECK (last_error_code IS NULL OR char_length(last_error_code) <= 100),
    CHECK ((kind = 'welcome' AND game_id IS NULL) OR
           (kind = 'draw_result' AND game_id IS NOT NULL)),
    FOREIGN KEY (game_id, user_id) REFERENCES game_members (game_id, user_id)
);

CREATE UNIQUE INDEX mail_outbox_welcome_once_uq ON mail_outbox (user_id)
    WHERE kind = 'welcome';
CREATE UNIQUE INDEX mail_outbox_draw_once_uq ON mail_outbox (game_id, user_id)
    WHERE kind = 'draw_result';
CREATE INDEX mail_outbox_pending_idx ON mail_outbox (available_at, id)
    WHERE sent_at IS NULL;
