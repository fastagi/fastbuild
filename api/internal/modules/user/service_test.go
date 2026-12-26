package user

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"

	"github.com/fastagi/fastbuild/api/internal/capabilities/crypto"
	"github.com/fastagi/fastbuild/api/internal/domain"
	"github.com/fastagi/fastbuild/api/internal/infra/events"
	testplatform "github.com/fastagi/fastbuild/api/internal/infra/testing"
)

type fakeRepo struct {
	createFn         func(context.Context, *domain.User) error
	updateFn         func(context.Context, *domain.User) error
	recordLoginFn    func(context.Context, uint, time.Time) error
	deleteFn         func(context.Context, uint) error
	findByIDFn       func(context.Context, uint) (*domain.User, error)
	findByEmailFn    func(context.Context, string) (*domain.User, error)
	findByUsernameFn func(context.Context, string) (*domain.User, error)
	findByLoginFn    func(context.Context, string) (*domain.User, error)
	findAllFn        func(context.Context, int, int) ([]*domain.User, int64, error)
	storeResetFn     func(context.Context, uint, string, time.Time) error
	resetByTokenFn   func(context.Context, string, string, time.Time) error
	updatePasswordFn func(context.Context, uint, string, time.Time) error
}

type fakeSessionIssuer struct {
	issueErr error
	audience domain.SessionAudience
}

func (s *fakeSessionIssuer) Issue(
	_ context.Context,
	_ *domain.User,
	audience domain.SessionAudience,
) (*IssuedAuthenticationSession, error) {
	s.audience = audience
	if s.issueErr != nil {
		return nil, s.issueErr
	}
	return &IssuedAuthenticationSession{
		AccessToken: "test-session-credential",
		TokenType:   "Bearer",
		ExpiresIn:   3600,
	}, nil
}

type fakeUserMailer struct {
	passwordResetErr error
	passwordResetCtx context.Context
}

func (m *fakeUserMailer) IsConfigured() bool {
	return true
}

func (m *fakeUserMailer) SendPasswordResetEmail(ctx context.Context, _ string, _ string) error {
	m.passwordResetCtx = ctx
	return m.passwordResetErr
}

func (m *fakeUserMailer) SendWelcomeEmail(context.Context, string, string) error {
	return nil
}

func (r *fakeRepo) Create(ctx context.Context, user *domain.User) error {
	if r.createFn != nil {
		return r.createFn(ctx, user)
	}
	return nil
}

func (r *fakeRepo) Update(ctx context.Context, user *domain.User) error {
	if r.updateFn != nil {
		return r.updateFn(ctx, user)
	}
	return nil
}

func (r *fakeRepo) RecordLogin(ctx context.Context, userID uint, at time.Time) error {
	if r.recordLoginFn != nil {
		return r.recordLoginFn(ctx, userID, at)
	}
	return nil
}

func (r *fakeRepo) Delete(ctx context.Context, id uint) error {
	if r.deleteFn != nil {
		return r.deleteFn(ctx, id)
	}
	return nil
}

func (r *fakeRepo) DeleteAccount(ctx context.Context, id uint, check func(context.Context) error) error {
	if check != nil {
		if err := check(ctx); err != nil {
			return err
		}
	}
	return r.Delete(ctx, id)
}

func (r *fakeRepo) FindByID(ctx context.Context, id uint) (*domain.User, error) {
	if r.findByIDFn != nil {
		return r.findByIDFn(ctx, id)
	}
	return nil, gorm.ErrRecordNotFound
}

func (r *fakeRepo) FindByEmail(ctx context.Context, email string) (*domain.User, error) {
	if r.findByEmailFn != nil {
		return r.findByEmailFn(ctx, email)
	}
	return nil, gorm.ErrRecordNotFound
}

func (r *fakeRepo) FindByUsername(ctx context.Context, username string) (*domain.User, error) {
	if r.findByUsernameFn != nil {
		return r.findByUsernameFn(ctx, username)
	}
	return nil, gorm.ErrRecordNotFound
}

func (r *fakeRepo) FindByLoginIdentifier(ctx context.Context, identifier string) (*domain.User, error) {
	if r.findByLoginFn != nil {
		return r.findByLoginFn(ctx, identifier)
	}
	return nil, gorm.ErrRecordNotFound
}

func (r *fakeRepo) FindAll(ctx context.Context, page, pageSize int) ([]*domain.User, int64, error) {
	if r.findAllFn != nil {
		return r.findAllFn(ctx, page, pageSize)
	}
	return nil, 0, nil
}

func (r *fakeRepo) StorePasswordResetToken(ctx context.Context, userID uint, tokenHash string, expiresAt time.Time) error {
	if r.storeResetFn != nil {
		return r.storeResetFn(ctx, userID, tokenHash, expiresAt)
	}
	return nil
}

func (r *fakeRepo) ResetPasswordWithToken(ctx context.Context, tokenHash string, passwordHash string, now time.Time) error {
	if r.resetByTokenFn != nil {
		return r.resetByTokenFn(ctx, tokenHash, passwordHash, now)
	}
	return nil
}

func (r *fakeRepo) UpdatePasswordAndRevokeSessions(ctx context.Context, userID uint, passwordHash string, now time.Time) error {
	if r.updatePasswordFn != nil {
		return r.updatePasswordFn(ctx, userID, passwordHash, now)
	}
	return nil
}

func newTestService(repo userRepository) *service {
	svc := NewService(repo, repo.(passwordResetStore), &fakeSessionIssuer{}, events.NewEventBus(), &fakeUserMailer{}, NewAccountDeletionPolicy())
	svc.runPasswordReset = runInline
	return svc
}

func mustHashTestPassword(t *testing.T) string {
	t.Helper()
	hash, err := bcrypt.GenerateFromPassword([]byte("password123"), bcrypt.DefaultCost)
	if err != nil {
		t.Fatalf("failed to hash password: %v", err)
	}
	return string(hash)
}

func TestServiceRegisterSuccess(t *testing.T) {
	var created *domain.User

	svc := newTestService(&fakeRepo{
		findByEmailFn: func(context.Context, string) (*domain.User, error) {
			return nil, gorm.ErrRecordNotFound
		},
		createFn: func(_ context.Context, user *domain.User) error {
			created = user
			return nil
		},
	})

	user, err := svc.Register(context.Background(), &UserRegisterRequest{
		Username: "alice",
		Email:    "alice@example.com",
		Password: "password123",
		Nickname: "Alice",
		Phone:    "123",
	})

	assert.NoError(t, err)
	assert.NotNil(t, user)
	assert.NotNil(t, created)
	assert.Equal(t, "alice", created.Username)
	assert.Equal(t, "alice@example.com", created.Email)
	assert.Equal(t, "Alice", created.Nickname)
	assert.NotEqual(t, "password123", created.Password)
	assert.NoError(t, bcrypt.CompareHashAndPassword([]byte(created.Password), []byte("password123")))
}

func TestServiceRegisterReturnsDomainErrorWhenEmailExists(t *testing.T) {
	svc := newTestService(&fakeRepo{
		findByUsernameFn: func(context.Context, string) (*domain.User, error) {
			return nil, gorm.ErrRecordNotFound
		},
		findByEmailFn: func(context.Context, string) (*domain.User, error) {
			return &domain.User{ID: 1, Email: "alice@example.com"}, nil
		},
	})

	user, err := svc.Register(context.Background(), &UserRegisterRequest{
		Username: "alice",
		Email:    "alice@example.com",
		Password: "password123",
	})

	assert.Nil(t, user)
	assert.ErrorIs(t, err, domain.ErrEmailAlreadyExists)
}

func TestServiceRegisterReturnsDomainErrorWhenUsernameExists(t *testing.T) {
	svc := newTestService(&fakeRepo{
		findByUsernameFn: func(context.Context, string) (*domain.User, error) {
			return &domain.User{ID: 1, Username: "alice"}, nil
		},
	})

	user, err := svc.Register(context.Background(), &UserRegisterRequest{
		Username: "alice",
		Email:    "alice@example.com",
		Password: "password123",
	})

	assert.Nil(t, user)
	assert.ErrorIs(t, err, domain.ErrUsernameAlreadyExists)
}

func TestServiceRegisterFailsFastOnLookupError(t *testing.T) {
	svc := newTestService(&fakeRepo{
		findByUsernameFn: func(context.Context, string) (*domain.User, error) {
			return nil, gorm.ErrRecordNotFound
		},
		findByEmailFn: func(context.Context, string) (*domain.User, error) {
			return nil, errors.New("db unavailable")
		},
	})

	user, err := svc.Register(context.Background(), &UserRegisterRequest{
		Username: "alice",
		Email:    "alice@example.com",
		Password: "password123",
	})

	assert.Nil(t, user)
	assert.EqualError(t, err, "failed to check existing email: db unavailable")
}

func TestServiceLoginFindsEmailIdentifierAndUpdatesLastLogin(t *testing.T) {
	var recordedFor uint
	fullRowWrites := 0
	hashedPassword := mustHashTestPassword(t)

	svc := newTestService(&fakeRepo{
		findByLoginFn: func(context.Context, string) (*domain.User, error) {
			return &domain.User{
				ID:       42,
				Username: "alice",
				Email:    "alice@example.com",
				Password: hashedPassword,
				Status:   1,
			}, nil
		},
		updateFn: func(context.Context, *domain.User) error {
			fullRowWrites++
			return nil
		},
		recordLoginFn: func(_ context.Context, userID uint, _ time.Time) error {
			recordedFor = userID
			return nil
		},
	})

	resp, err := svc.Login(context.Background(), &UserLoginRequest{
		Username: "alice@example.com",
		Password: "password123",
	})

	assert.NoError(t, err)
	assert.NotNil(t, resp)
	assert.NotEmpty(t, resp.AccessToken)
	assert.Equal(t, uint(42), resp.User.ID)
	assert.Equal(t, uint(42), recordedFor)
	assert.Zero(t, fullRowWrites, "sign-in must not write the account row it read")
}

func TestServiceLoginReturnsInvalidCredentialsOnWrongPassword(t *testing.T) {
	svc := newTestService(&fakeRepo{
		findByLoginFn: func(context.Context, string) (*domain.User, error) {
			return &domain.User{
				ID:       1,
				Username: "alice",
				Email:    "alice@example.com",
				Password: mustHashTestPassword(t),
				Status:   1,
			}, nil
		},
	})

	resp, err := svc.Login(context.Background(), &UserLoginRequest{
		Username: "alice",
		Password: "wrong-password",
	})

	assert.Nil(t, resp)
	assert.ErrorIs(t, err, domain.ErrInvalidCredentials)
}

func TestServiceLoginFailsFastOnIdentifierLookupError(t *testing.T) {
	svc := newTestService(&fakeRepo{
		findByLoginFn: func(context.Context, string) (*domain.User, error) {
			return nil, errors.New("db unavailable")
		},
	})

	resp, err := svc.Login(context.Background(), &UserLoginRequest{
		Username: "alice",
		Password: "password123",
	})

	assert.Nil(t, resp)
	assert.EqualError(t, err, "failed to lookup login identifier: db unavailable")
}

func TestServiceLoginUsesDummyHashForUnknownIdentifier(t *testing.T) {
	svc := newTestService(&fakeRepo{
		findByLoginFn: func(context.Context, string) (*domain.User, error) {
			return nil, gorm.ErrRecordNotFound
		},
	})

	var comparedHash string
	svc.verifyPassword = func(hash, _ []byte) error {
		comparedHash = string(hash)
		return bcrypt.ErrMismatchedHashAndPassword
	}

	resp, err := svc.Login(context.Background(), &UserLoginRequest{
		Username: "missing@example.com",
		Password: "password123",
	})

	assert.Nil(t, resp)
	assert.ErrorIs(t, err, domain.ErrInvalidCredentials)
	assert.Equal(t, dummyPasswordHash, comparedHash)
}

func TestServiceLoginDoesNotRevealDisabledAccount(t *testing.T) {
	svc := newTestService(&fakeRepo{
		findByLoginFn: func(context.Context, string) (*domain.User, error) {
			return &domain.User{
				ID:       1,
				Username: "disabled-user",
				Password: mustHashTestPassword(t),
				Status:   0,
			}, nil
		},
	})

	resp, err := svc.Login(context.Background(), &UserLoginRequest{
		Username: "disabled-user",
		Password: "password123",
	})

	assert.Nil(t, resp)
	assert.ErrorIs(t, err, domain.ErrInvalidCredentials)
	assert.NotErrorIs(t, err, domain.ErrAccountDisabled)
}

func TestServiceChangePasswordReturnsInvalidCredentialsOnWrongOldPassword(t *testing.T) {
	svc := newTestService(&fakeRepo{
		findByIDFn: func(context.Context, uint) (*domain.User, error) {
			return &domain.User{
				ID:       7,
				Password: mustHashTestPassword(t),
				Status:   1,
			}, nil
		},
	})

	err := svc.ChangePassword(context.Background(), 7, &UserChangePasswordRequest{
		OldPassword: "wrong-password",
		NewPassword: "new-password-123",
	})

	assert.ErrorIs(t, err, domain.ErrInvalidCredentials)
}

func TestServiceProfileOperationsPreserveServiceUnavailable(t *testing.T) {
	svc := newTestService(&fakeRepo{
		findByIDFn: func(context.Context, uint) (*domain.User, error) {
			return nil, domain.ErrServiceUnavailable
		},
	})

	if _, err := svc.GetProfile(context.Background(), 7); !errors.Is(err, domain.ErrServiceUnavailable) {
		t.Fatalf("GetProfile() error = %v, want service unavailable", err)
	}
	if _, err := svc.UpdateProfile(context.Background(), 7, &UserUpdateRequest{}); !errors.Is(err, domain.ErrServiceUnavailable) {
		t.Fatalf("UpdateProfile() error = %v, want service unavailable", err)
	}
	if err := svc.ChangePassword(context.Background(), 7, &UserChangePasswordRequest{}); !errors.Is(err, domain.ErrServiceUnavailable) {
		t.Fatalf("ChangePassword() error = %v, want service unavailable", err)
	}
}

func TestServiceRequestPasswordResetDoesNotEnumerateUnknownEmail(t *testing.T) {
	svc := newTestService(&fakeRepo{
		findByEmailFn: func(context.Context, string) (*domain.User, error) {
			return nil, gorm.ErrRecordNotFound
		},
	})

	err := svc.RequestPasswordReset(context.Background(), &UserPasswordResetRequest{
		Email: "missing@example.com",
	})

	assert.NoError(t, err)
}

func TestServiceRequestPasswordResetStoresHashedToken(t *testing.T) {
	var storedUserID uint
	var storedTokenHash string
	var storedExpiresAt time.Time

	svc := newTestService(&fakeRepo{
		findByEmailFn: func(context.Context, string) (*domain.User, error) {
			return &domain.User{ID: 42, Email: "alice@example.com"}, nil
		},
		storeResetFn: func(_ context.Context, userID uint, tokenHash string, expiresAt time.Time) error {
			storedUserID = userID
			storedTokenHash = tokenHash
			storedExpiresAt = expiresAt
			return nil
		},
	})

	err := svc.RequestPasswordReset(context.Background(), &UserPasswordResetRequest{
		Email: "alice@example.com",
	})

	assert.NoError(t, err)
	assert.Equal(t, uint(42), storedUserID)
	assert.Len(t, storedTokenHash, 64)
	assert.WithinDuration(t, time.Now().Add(30*time.Minute), storedExpiresAt, 5*time.Second)
}

func TestServiceRequestPasswordResetPropagatesContextToMailer(t *testing.T) {
	type contextKey string
	const key contextKey = "request"
	ctx := context.WithValue(context.Background(), key, "req_123")
	mailer := &fakeUserMailer{}
	repo := &fakeRepo{
		findByEmailFn: func(context.Context, string) (*domain.User, error) {
			return &domain.User{ID: 42, Email: "alice@example.com"}, nil
		},
	}
	svc := NewService(
		repo,
		repo,
		&fakeSessionIssuer{},
		events.NewEventBus(),
		mailer,
		NewAccountDeletionPolicy(),
	)
	svc.runPasswordReset = runInline

	err := svc.RequestPasswordReset(ctx, &UserPasswordResetRequest{Email: "alice@example.com"})
	if err != nil {
		t.Fatalf("RequestPasswordReset() error = %v", err)
	}
	if mailer.passwordResetCtx == nil || mailer.passwordResetCtx.Value(key) != "req_123" {
		t.Fatalf("mailer context = %v, want request value", mailer.passwordResetCtx)
	}
}

func TestServiceRegisterDetachesFireAndForgetEventFromCanceledRequest(t *testing.T) {
	eventBus := events.NewEventBus()
	delivered := make(chan struct{}, 1)
	eventBus.Subscribe(domain.EventUserCreated, func(context.Context, events.Event) error {
		delivered <- struct{}{}
		return nil
	})
	repo := &fakeRepo{}
	svc := NewService(
		repo,
		repo,
		&fakeSessionIssuer{},
		eventBus,
		&fakeUserMailer{},
		NewAccountDeletionPolicy(),
	)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := svc.Register(ctx, &UserRegisterRequest{
		Username: "alice",
		Email:    "alice@example.com",
		Password: "password123",
	})
	if err != nil {
		t.Fatalf("Register() error = %v", err)
	}

	select {
	case <-delivered:
	case <-time.After(time.Second):
		t.Fatal("user.created handler did not run after request cancellation")
	}
}

func TestServiceRequestPasswordResetDoesNotExposeAccountSpecificProcessingFailure(t *testing.T) {
	tests := []struct {
		name      string
		lookupErr error
		storeErr  error
		mailErr   error
	}{
		{name: "account lookup failure", lookupErr: errors.New("lookup unavailable")},
		{name: "token store failure", storeErr: errors.New("store unavailable")},
		{name: "mail delivery failure", mailErr: errors.New("mail unavailable")},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo := &fakeRepo{
				findByEmailFn: func(context.Context, string) (*domain.User, error) {
					if tt.lookupErr != nil {
						return nil, tt.lookupErr
					}
					return &domain.User{ID: 42, Email: "alice@example.com"}, nil
				},
				storeResetFn: func(context.Context, uint, string, time.Time) error {
					return tt.storeErr
				},
			}
			svc := NewService(
				repo,
				repo,
				&fakeSessionIssuer{},
				events.NewEventBus(),
				&fakeUserMailer{passwordResetErr: tt.mailErr},
				NewAccountDeletionPolicy(),
			)
			svc.runPasswordReset = runInline

			err := svc.RequestPasswordReset(context.Background(), &UserPasswordResetRequest{
				Email: "alice@example.com",
			})

			assert.NoError(t, err)
		})
	}
}

func TestServiceConfirmPasswordResetHashesNewPassword(t *testing.T) {
	var seenTokenHash string
	var seenPasswordHash string

	svc := newTestService(&fakeRepo{
		resetByTokenFn: func(_ context.Context, tokenHash string, passwordHash string, _ time.Time) error {
			seenTokenHash = tokenHash
			seenPasswordHash = passwordHash
			return nil
		},
	})

	err := svc.ConfirmPasswordReset(context.Background(), &UserPasswordResetConfirmRequest{
		Token:       "reset-token-value",
		NewPassword: "new-password-123",
	})

	assert.NoError(t, err)
	assert.Len(t, seenTokenHash, 64)
	assert.NotEqual(t, "new-password-123", seenPasswordHash)
	assert.NoError(t, bcrypt.CompareHashAndPassword([]byte(seenPasswordHash), []byte("new-password-123")))
}

func TestServiceConfirmPasswordResetReturnsDomainErrorFromResetStore(t *testing.T) {
	svc := newTestService(&fakeRepo{
		resetByTokenFn: func(context.Context, string, string, time.Time) error {
			return domain.ErrPasswordResetTokenExpired
		},
	})

	err := svc.ConfirmPasswordReset(context.Background(), &UserPasswordResetConfirmRequest{
		Token:       "expired-token",
		NewPassword: "new-password-123",
	})

	assert.ErrorIs(t, err, domain.ErrPasswordResetTokenExpired)
}

type countingSessionIssuer struct {
	issued int
}

func (s *countingSessionIssuer) Issue(context.Context, *domain.User, domain.SessionAudience) (*IssuedAuthenticationSession, error) {
	s.issued++
	return &IssuedAuthenticationSession{AccessToken: "issued-credential", TokenType: "Bearer", ExpiresIn: 3600}, nil
}

func TestServiceSignInAuthorizesBeforeIssuingSession(t *testing.T) {
	repo := &fakeRepo{
		findByLoginFn: func(context.Context, string) (*domain.User, error) {
			return &domain.User{ID: 7, Username: "ops", Password: mustHashTestPassword(t), Status: 1}, nil
		},
	}
	sessions := &countingSessionIssuer{}
	svc := NewService(repo, repo, sessions, events.NewEventBus(), &fakeUserMailer{}, NewAccountDeletionPolicy())

	_, err := svc.SignIn(context.Background(), "ops", "password123", "", domain.SessionAudienceOperator, func(context.Context, *domain.User) error {
		return domain.ErrOperatorForbidden
	})
	require.ErrorIs(t, err, domain.ErrOperatorForbidden)
	assert.Zero(t, sessions.issued, "a rejected caller must never receive a session")

	var authorized *domain.User
	issued, err := svc.SignIn(context.Background(), "ops", "password123", "", domain.SessionAudienceOperator, func(_ context.Context, user *domain.User) error {
		authorized = user
		return nil
	})
	require.NoError(t, err)
	assert.Equal(t, 1, sessions.issued)
	assert.Equal(t, "issued-credential", issued.Credential)
	assert.Equal(t, uint(7), authorized.ID)
	assert.True(t, issued.ExpiresAt.After(time.Now()))

	_, err = svc.SignIn(context.Background(), "ops", "wrong-password", "", domain.SessionAudienceOperator, func(context.Context, *domain.User) error {
		t.Fatal("authorize must not run for invalid credentials")
		return nil
	})
	require.ErrorIs(t, err, domain.ErrInvalidCredentials)
	assert.Equal(t, 1, sessions.issued)
}

var _ templateMailSender = (*testplatform.FakeMailer)(nil)

func TestServiceRequestPasswordResetEmailsATokenMatchingTheStoredHash(t *testing.T) {
	var storedHash string
	repo := &fakeRepo{
		findByEmailFn: func(context.Context, string) (*domain.User, error) {
			return &domain.User{ID: 5, Email: "ada@example.test", Status: 1}, nil
		},
		storeResetFn: func(_ context.Context, _ uint, tokenHash string, _ time.Time) error {
			storedHash = tokenHash
			return nil
		},
	}
	mailer := testplatform.NewFakeMailer()
	svc := NewService(repo, repo, &fakeSessionIssuer{}, events.NewEventBus(), newUserMailer(mailer), NewAccountDeletionPolicy())
	svc.runPasswordReset = runInline

	require.NoError(t, svc.RequestPasswordReset(context.Background(), &UserPasswordResetRequest{Email: "ada@example.test"}))

	sent := mailer.AssertSent(t, "ada@example.test", "password_reset")
	data, ok := sent.Data.(passwordResetMailData)
	require.True(t, ok)
	assert.Equal(t, crypto.SHA256Hex(data.Token), storedHash, "only the hash of the emailed token may be stored")
	assert.Contains(t, sent.Text, data.Token)
}

func TestServiceRequestPasswordResetSendsNothingForUnknownEmail(t *testing.T) {
	repo := &fakeRepo{}
	mailer := testplatform.NewFakeMailer()
	svc := NewService(repo, repo, &fakeSessionIssuer{}, events.NewEventBus(), newUserMailer(mailer), NewAccountDeletionPolicy())
	svc.runPasswordReset = runInline

	require.NoError(t, svc.RequestPasswordReset(context.Background(), &UserPasswordResetRequest{Email: "ghost@example.test"}))
	mailer.AssertNothingSent(t)
}

func TestCurrentUserLookupsKeepDatabaseFailuresDistinctFromMissingAccounts(t *testing.T) {
	queryFailure := errors.New("cached plan must not change result type")
	for _, test := range []struct {
		name    string
		lookup  error
		want    error
		notWant error
	}{
		{name: "missing account", lookup: gorm.ErrRecordNotFound, want: domain.ErrUserNotFound},
		{name: "database unavailable", lookup: domain.ErrServiceUnavailable, want: domain.ErrServiceUnavailable},
		{name: "query failure", lookup: queryFailure, want: queryFailure, notWant: domain.ErrUserNotFound},
	} {
		t.Run(test.name, func(t *testing.T) {
			svc := newTestService(&fakeRepo{
				findByIDFn: func(context.Context, uint) (*domain.User, error) { return nil, test.lookup },
			})
			_, profileErr := svc.GetProfile(context.Background(), 7)
			_, updateErr := svc.UpdateProfile(context.Background(), 7, &UserUpdateRequest{})
			passwordErr := svc.ChangePassword(context.Background(), 7, &UserChangePasswordRequest{})
			for _, err := range []error{profileErr, updateErr, passwordErr} {
				assert.ErrorIs(t, err, test.want)
				if test.notWant != nil {
					assert.NotErrorIs(t, err, test.notWant)
				}
			}
		})
	}
}
