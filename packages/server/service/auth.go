package service

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/meshploy/packages/db"
	"github.com/pquerna/otp"
	"github.com/pquerna/otp/totp"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"
)

// Registration failures a caller must be able to tell apart. The handler used
// to report every Register error as "username or email already exists", which
// would have turned a wrong setup token into a message about a duplicate email.
var (
	ErrRegistrationClosed = errors.New("registration is disabled — this instance already has an owner")
	ErrInvalidSetupToken  = errors.New("invalid or missing setup token; the installer printed it, and `sudo meshploy setup-token show` on the gateway prints it again")
)

type AuthService struct {
	db                  *gorm.DB
	sessions            *ConsoleSessionService
	notif               *NotificationService
	onFirstRegistration func(ctx context.Context, orgID uuid.UUID)

	// setupToken, when set, must be presented to claim a server that has no
	// users yet. Empty means no check - see config.SetupToken.
	setupToken string
}

type RegisterInput struct {
	Username string
	Email    string
	Password string
	// SetupToken is checked only for the first registration on a server.
	SetupToken string
}

type LoginInput struct {
	Email       string
	Password    string
	DeviceToken string
	Client      Client
}

type LoginResult struct {
	Token        string
	TOTPRequired bool
	MFAToken     string
}

type CompleteTOTPLoginResult struct {
	Token       string
	DeviceToken string // non-empty only when trust_device was true
}

// RegistrationOpen returns true when no users exist yet (first-boot).
func (s *AuthService) RegistrationOpen(ctx context.Context) (bool, error) {
	var count int64
	if err := s.db.WithContext(ctx).Model(&db.User{}).Count(&count).Error; err != nil {
		return false, err
	}
	return count == 0, nil
}

// Register creates a new user and provisions a default organization with the
// user as owner - all within a single transaction.
// Returns an error if any user already exists (registration is first-boot only).
func (s *AuthService) Register(ctx context.Context, in RegisterInput) (*db.User, error) {
	open, err := s.RegistrationOpen(ctx)
	if err != nil {
		return nil, err
	}
	if !open {
		return nil, ErrRegistrationClosed
	}

	// The first account on a server owns it, so claiming one must require
	// something only the operator has: the token install.sh printed. Compared in
	// constant time - it is a bearer credential, and a comparison that returns
	// early leaks its prefix to anyone who can time the request.
	if s.setupToken != "" &&
		subtle.ConstantTimeCompare([]byte(in.SetupToken), []byte(s.setupToken)) != 1 {
		return nil, ErrInvalidSetupToken
	}

	hashed, err := bcrypt.GenerateFromPassword([]byte(in.Password), bcrypt.DefaultCost)
	if err != nil {
		return nil, err
	}

	user := &db.User{
		Username: in.Username,
		Email:    in.Email,
		Password: string(hashed),
	}

	var org db.Organization
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(user).Error; err != nil {
			return err
		}

		org = db.Organization{
			Name: in.Username + "'s Organization",
			Slug: in.Username,
		}
		if err := tx.Create(&org).Error; err != nil {
			return err
		}

		if err := tx.Create(&db.OrganizationMember{
			OrganizationID: org.ID,
			UserID:         user.ID,
			Role:           db.RoleOwner,
		}).Error; err != nil {
			return err
		}

		// A project to land in. An empty console asks somebody to invent
		// structure before they have anything to put in it, and everything that
		// creates something - a service, a route from Discovery - needs a
		// project to create it in.
		return CreateDefaultProject(tx, org.ID)
	})
	if err != nil {
		return nil, err
	}

	// Done before answering, not after: the console opens on the overview the
	// moment this returns, and asks at once for the gateway node and domain
	// this writes. They are a few rows, and an account whose first page says
	// "No domain is configured" for a domain it has is a wrong first page.
	// Not cancelled with the request: half a seeding is worse than a slow one.
	if s.onFirstRegistration != nil {
		s.onFirstRegistration(context.WithoutCancel(ctx), org.ID)
	}

	return user, nil
}

// Login validates credentials. If the user has 2FA enabled it returns an
// MFA token (short-lived, mfa_pending claim) instead of a full JWT.
func (s *AuthService) Login(ctx context.Context, in LoginInput, jwtSecret string) (LoginResult, error) {
	if !passwordAttempts.Allow(in.Email) {
		return LoginResult{}, ErrTooManyAttempts
	}
	var user db.User
	err := s.db.WithContext(ctx).Where("email = ?", in.Email).First(&user).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return LoginResult{}, errors.New("invalid credentials")
		}
		return LoginResult{}, err
	}

	if err := bcrypt.CompareHashAndPassword([]byte(user.Password), []byte(in.Password)); err != nil {
		return LoginResult{}, errors.New("invalid credentials")
	}

	if user.TOTPEnabled {
		if in.DeviceToken != "" && s.validateDeviceToken(ctx, user.ID, in.DeviceToken) {
			token, err := s.signIn(ctx, user.ID, in.Client, jwtSecret)
			if err != nil {
				return LoginResult{}, err
			}
			return LoginResult{Token: token}, nil
		}

		mfaTok := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{
			"uid":         user.ID.String(),
			"mfa_pending": true,
			"pwd":         passwordMark(&user),
			"exp":         time.Now().Add(5 * time.Minute).Unix(),
		})
		mfaStr, err := mfaTok.SignedString([]byte(jwtSecret))
		if err != nil {
			return LoginResult{}, err
		}
		return LoginResult{TOTPRequired: true, MFAToken: mfaStr}, nil
	}

	token, err := s.signIn(ctx, user.ID, in.Client, jwtSecret)
	if err != nil {
		return LoginResult{}, err
	}
	return LoginResult{Token: token}, nil
}

// errPasswordChanged is a sign-in whose password was right when it began and
// has been changed since.
var errPasswordChanged = errors.New("the password was changed since this sign-in began: sign in again")

// passwordMark ties an MFA token to the password it was given for. The token
// can be read by its holder, so it carries a hash of the salted hash, which
// tells them nothing.
func passwordMark(user *db.User) string {
	return hashToken(user.Password)
}

// CompleteTOTPLogin validates the MFA token + TOTP code and returns a full JWT.
// If trustDevice is true it also issues a 30-day device token.
func (s *AuthService) CompleteTOTPLogin(ctx context.Context, mfaToken, code, jwtSecret string, trustDevice bool, client Client) (CompleteTOTPLoginResult, error) {
	tok, err := jwt.Parse(mfaToken, func(t *jwt.Token) (any, error) {
		if _, ok := t.Method.(*jwt.SigningMethodHMAC); !ok {
			return nil, jwt.ErrSignatureInvalid
		}
		return []byte(jwtSecret), nil
	})
	if err != nil || !tok.Valid {
		return CompleteTOTPLoginResult{}, errors.New("invalid or expired MFA token")
	}
	claims, ok := tok.Claims.(jwt.MapClaims)
	if !ok || claims["mfa_pending"] != true {
		return CompleteTOTPLoginResult{}, errors.New("invalid MFA token")
	}
	userIDStr, _ := claims["uid"].(string)
	userID, err := uuid.Parse(userIDStr)
	if err != nil {
		return CompleteTOTPLoginResult{}, errors.New("invalid MFA token")
	}
	if !codeAttempts.Allow(userID.String()) {
		return CompleteTOTPLoginResult{}, ErrTooManyAttempts
	}

	var user db.User
	if err := s.db.WithContext(ctx).First(&user, "id = ?", userID).Error; err != nil {
		return CompleteTOTPLoginResult{}, errors.New("user not found")
	}
	if claims["pwd"] != passwordMark(&user) {
		return CompleteTOTPLoginResult{}, errPasswordChanged
	}
	if !user.TOTPEnabled || string(user.TOTPSecret) == "" {
		return CompleteTOTPLoginResult{}, errors.New("2FA not enabled")
	}
	if err := s.useTOTPCode(ctx, &user, code); err != nil {
		return CompleteTOTPLoginResult{}, err
	}

	fullToken, err := s.signIn(ctx, userID, client, jwtSecret)
	if err != nil {
		return CompleteTOTPLoginResult{}, err
	}

	result := CompleteTOTPLoginResult{Token: fullToken}
	if trustDevice {
		dt, err := s.TrustDevice(ctx, userID, truncateString(client.UserAgent, 200))
		if err == nil {
			result.DeviceToken = dt
		}
	}
	return result, nil
}

// TrustDevice creates a new trusted device record and returns the raw token to store as a cookie.
func (s *AuthService) TrustDevice(ctx context.Context, userID uuid.UUID, deviceName string) (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	rawToken := hex.EncodeToString(b)
	td := db.TrustedDevice{
		UserID:     userID,
		TokenHash:  hashToken(rawToken),
		DeviceName: deviceName,
		ExpiresAt:  time.Now().Add(30 * 24 * time.Hour),
	}
	if err := s.db.WithContext(ctx).Create(&td).Error; err != nil {
		return "", err
	}
	return rawToken, nil
}

func (s *AuthService) validateDeviceToken(ctx context.Context, userID uuid.UUID, rawToken string) bool {
	var td db.TrustedDevice
	err := s.db.WithContext(ctx).Where(
		"user_id = ? AND token_hash = ? AND expires_at > NOW()",
		userID, hashToken(rawToken),
	).First(&td).Error
	return err == nil
}

func hashToken(raw string) string {
	h := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(h[:])
}

// ChangePassword verifies the current password and updates it to the new one,
// and ends every other console session of the person: whoever else signed in
// with the old password is signed out, and no device skips the second factor
// any more. keep is the session making the change.
func (s *AuthService) ChangePassword(ctx context.Context, userID uuid.UUID, currentPassword, newPassword string, keep uuid.UUID) error {
	var user db.User
	if err := s.db.WithContext(ctx).First(&user, "id = ?", userID).Error; err != nil {
		return err
	}
	if err := checkPassword(&user, currentPassword); err != nil {
		return err
	}
	hashed, err := bcrypt.GenerateFromPassword([]byte(newPassword), bcrypt.DefaultCost)
	if err != nil {
		return err
	}
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&user).Update("password", string(hashed)).Error; err != nil {
			return err
		}
		if err := forgetTrustedDevices(tx, userID); err != nil {
			return err
		}
		_, err := s.sessions.revokeOthers(ctx, tx, userID, keep)
		return err
	})
}

// checkPassword asks a signed-in person for their password again.
func checkPassword(user *db.User, password string) error {
	if user.Password == "" {
		return ErrNoPassword
	}
	if !sessionPasswordAttempts.Allow(user.ID.String()) {
		return ErrTooManyAttempts
	}
	if err := bcrypt.CompareHashAndPassword([]byte(user.Password), []byte(password)); err != nil {
		return errors.New("current password is incorrect")
	}
	return nil
}

// ForgetTrustedDevices makes every device of the person ask for the second
// factor again at its next sign-in.
func (s *AuthService) ForgetTrustedDevices(ctx context.Context, userID uuid.UUID) error {
	return forgetTrustedDevices(s.db.WithContext(ctx), userID)
}

func forgetTrustedDevices(q *gorm.DB, userID uuid.UUID) error {
	return q.Where("user_id = ?", userID).Delete(&db.TrustedDevice{}).Error
}

// useTOTPCode accepts an authenticator code once: one already used, or older
// than the last used, is refused, though its time has not run out. Of two
// attempts at once, one wins.
func (s *AuthService) useTOTPCode(ctx context.Context, user *db.User, code string) error {
	const period = 30
	step := time.Now().Unix() / period
	// One step either side, for a clock a little off.
	for _, at := range []int64{step - 1, step, step + 1} {
		ok, err := totp.ValidateCustom(code, string(user.TOTPSecret), time.Unix(at*period, 0), totp.ValidateOpts{
			Period: period, Digits: otp.DigitsSix, Algorithm: otp.AlgorithmSHA1,
		})
		if err != nil || !ok {
			continue
		}
		res := s.db.WithContext(ctx).Model(&db.User{}).
			Where("id = ? AND totp_last_step < ?", user.ID, at).
			Update("totp_last_step", at)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return ErrCodeUsed
		}
		return nil
	}
	return errors.New("invalid code")
}

// useRecoveryCode spends one of the person's recovery codes. Of two attempts
// at once, one wins.
func (s *AuthService) useRecoveryCode(ctx context.Context, userID uuid.UUID, rawCode string) error {
	// Normalize: strip dashes, lowercase - matches how they were hashed at generation.
	normalized := strings.ReplaceAll(strings.ToLower(strings.TrimSpace(rawCode)), "-", "")
	res := s.db.WithContext(ctx).Model(&db.RecoveryCode{}).
		Where("user_id = ? AND code_hash = ? AND used_at IS NULL", userID, hashToken(normalized)).
		Update("used_at", time.Now())
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return errors.New("invalid or already used recovery code")
	}
	return nil
}

// GetMe returns the current user by ID.
func (s *AuthService) GetMe(ctx context.Context, userID uuid.UUID) (*db.User, error) {
	var user db.User
	if err := s.db.WithContext(ctx).First(&user, "id = ?", userID).Error; err != nil {
		return nil, err
	}
	return &user, nil
}

// SetupTOTP generates a new TOTP secret, persists it (not yet enabled), and
// returns the otpauth:// URL (for QR code) and the raw base32 secret.
// issuer is the name the authenticator app lists it under, which it keeps.
// Returns an error if 2FA is already enabled - user must disable first.
// It takes the password: with a session alone, someone else could enrol their
// own authenticator and lock the person out.
func (s *AuthService) SetupTOTP(ctx context.Context, userID uuid.UUID, password, issuer string) (otpURL, secret string, err error) {
	var user db.User
	if err = s.db.WithContext(ctx).First(&user, "id = ?", userID).Error; err != nil {
		return
	}
	if user.TOTPEnabled {
		err = errors.New("2FA is already enabled — disable it first before re-enrolling")
		return
	}

	if err = checkPassword(&user, password); err != nil {
		return
	}

	key, err := totp.Generate(totp.GenerateOpts{
		Issuer:      issuer,
		AccountName: user.Email,
	})
	if err != nil {
		return
	}

	secret = key.Secret()
	if err = s.db.WithContext(ctx).Model(&user).Updates(map[string]any{
		"totp_secret":    db.EncryptedString(secret),
		"totp_last_step": 0,
	}).Error; err != nil {
		return
	}

	return key.URL(), secret, nil
}

// VerifyAndEnableTOTP verifies the given TOTP code against the pending secret,
// enables 2FA, generates 8 one-time recovery codes, and returns the raw codes
// (only shown once - caller must display them to the user immediately).
func (s *AuthService) VerifyAndEnableTOTP(ctx context.Context, userID uuid.UUID, code string) ([]string, error) {
	var user db.User
	if err := s.db.WithContext(ctx).First(&user, "id = ?", userID).Error; err != nil {
		return nil, err
	}
	if user.TOTPEnabled {
		return nil, errors.New("2FA is already enabled")
	}
	if string(user.TOTPSecret) == "" {
		return nil, errors.New("run /me/totp/setup first")
	}
	if !sessionCodeAttempts.Allow(userID.String()) {
		return nil, ErrTooManyAttempts
	}
	if err := s.useTOTPCode(ctx, &user, code); err != nil {
		return nil, err
	}

	raw, hashes, err := generateRecoveryCodes(8)
	if err != nil {
		return nil, fmt.Errorf("generate recovery codes: %w", err)
	}

	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&user).Update("totp_enabled", true).Error; err != nil {
			return err
		}
		// Those an earlier version kept when two-factor was turned off.
		if err := forgetTrustedDevices(tx, userID); err != nil {
			return err
		}
		if err := tx.Where("user_id = ?", userID).Delete(&db.RecoveryCode{}).Error; err != nil {
			return err
		}
		for _, h := range hashes {
			if err := tx.Create(&db.RecoveryCode{UserID: userID, CodeHash: h}).Error; err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return raw, nil
}

// DisableTOTP clears all 2FA data, recovery codes and trusted devices included.
// code is the current TOTP code, or a recovery code for someone whose
// authenticator is gone.
//
// Every other console session of the person ends with it: a second factor
// taken away should not leave sessions it was meant to guard. keep is the
// session making the change.
func (s *AuthService) DisableTOTP(ctx context.Context, userID uuid.UUID, code string, keep uuid.UUID) error {
	var user db.User
	if err := s.db.WithContext(ctx).First(&user, "id = ?", userID).Error; err != nil {
		return err
	}
	if !user.TOTPEnabled {
		return errors.New("2FA is not enabled")
	}
	if !sessionCodeAttempts.Allow(userID.String()) {
		return ErrTooManyAttempts
	}
	var err error
	if len(code) == 6 {
		err = s.useTOTPCode(ctx, &user, code)
	} else {
		err = s.useRecoveryCode(ctx, userID, code)
	}
	if err != nil {
		return err
	}
	return s.clearTOTP(ctx, userID, keep)
}

// clearTOTP turns two-factor off and drops all that went with it: recovery
// codes, trusted devices, and every console session but keep.
func (s *AuthService) clearTOTP(ctx context.Context, userID, keep uuid.UUID) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&db.User{}).Where("id = ?", userID).Updates(map[string]any{
			"totp_enabled": false,
			"totp_secret":  "",
		}).Error; err != nil {
			return err
		}
		if err := forgetTrustedDevices(tx, userID); err != nil {
			return err
		}
		if err := tx.Where("user_id = ?", userID).Delete(&db.RecoveryCode{}).Error; err != nil {
			return err
		}
		_, err := s.sessions.revokeOthers(ctx, tx, userID, keep)
		return err
	})
}

// CompleteRecoveryLogin validates an MFA token + recovery code and returns a full JWT.
// The recovery code is marked used and cannot be reused.
func (s *AuthService) CompleteRecoveryLogin(ctx context.Context, mfaToken, rawCode, jwtSecret string, client Client) (CompleteTOTPLoginResult, error) {
	tok, err := jwt.Parse(mfaToken, func(t *jwt.Token) (any, error) {
		if _, ok := t.Method.(*jwt.SigningMethodHMAC); !ok {
			return nil, jwt.ErrSignatureInvalid
		}
		return []byte(jwtSecret), nil
	})
	if err != nil || !tok.Valid {
		return CompleteTOTPLoginResult{}, errors.New("invalid or expired MFA token")
	}
	claims, ok := tok.Claims.(jwt.MapClaims)
	if !ok || claims["mfa_pending"] != true {
		return CompleteTOTPLoginResult{}, errors.New("invalid MFA token")
	}
	userIDStr, _ := claims["uid"].(string)
	userID, err := uuid.Parse(userIDStr)
	if err != nil {
		return CompleteTOTPLoginResult{}, errors.New("invalid MFA token")
	}
	if !codeAttempts.Allow(userID.String()) {
		return CompleteTOTPLoginResult{}, ErrTooManyAttempts
	}

	var user db.User
	if err := s.db.WithContext(ctx).First(&user, "id = ?", userID).Error; err != nil {
		return CompleteTOTPLoginResult{}, errors.New("user not found")
	}
	if claims["pwd"] != passwordMark(&user) {
		return CompleteTOTPLoginResult{}, errPasswordChanged
	}
	if err := s.useRecoveryCode(ctx, userID, rawCode); err != nil {
		return CompleteTOTPLoginResult{}, err
	}

	fullToken, err := s.signIn(ctx, userID, client, jwtSecret)
	if err != nil {
		return CompleteTOTPLoginResult{}, err
	}
	return CompleteTOTPLoginResult{Token: fullToken}, nil
}

// RegenerateRecoveryCodes invalidates all existing recovery codes and issues a new set of 8.
// Requires the current TOTP code to confirm intent.
func (s *AuthService) RegenerateRecoveryCodes(ctx context.Context, userID uuid.UUID, totpCode string) ([]string, error) {
	var user db.User
	if err := s.db.WithContext(ctx).First(&user, "id = ?", userID).Error; err != nil {
		return nil, err
	}
	if !user.TOTPEnabled {
		return nil, errors.New("2FA is not enabled")
	}
	if !sessionCodeAttempts.Allow(userID.String()) {
		return nil, ErrTooManyAttempts
	}
	if err := s.useTOTPCode(ctx, &user, totpCode); err != nil {
		return nil, err
	}

	raw, hashes, err := generateRecoveryCodes(8)
	if err != nil {
		return nil, fmt.Errorf("generate recovery codes: %w", err)
	}

	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("user_id = ?", userID).Delete(&db.RecoveryCode{}).Error; err != nil {
			return err
		}
		for _, h := range hashes {
			if err := tx.Create(&db.RecoveryCode{UserID: userID, CodeHash: h}).Error; err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return raw, nil
}

// generateRecoveryCodes generates n one-time recovery codes.
// Returns raw codes (format: xxxxx-xxxxx-xxxxx-xxxxx) and their SHA-256 hashes for storage.
func generateRecoveryCodes(n int) (raw []string, hashes []string, err error) {
	for range n {
		b := make([]byte, 10)
		if _, err = rand.Read(b); err != nil {
			return
		}
		code := hex.EncodeToString(b)
		raw = append(raw, code[:5]+"-"+code[5:10]+"-"+code[10:15]+"-"+code[15:])
		hashes = append(hashes, hashToken(code))
	}
	return
}

// signIn starts a console session and returns the token that carries it: the
// person (uid) and the session (sid), which must still be live for the token
// to be good.
// SignInAs starts a console session for a person an edition has identified
// some other way, such as a one-time link it issued, and returns its token.
// It checks nothing itself: the caller's proof is the check.
func (s *AuthService) SignInAs(ctx context.Context, userID uuid.UUID, client Client, jwtSecret string) (string, error) {
	return s.signIn(ctx, userID, client, jwtSecret)
}

// appSessionReauthAt is the reauth_at of an app's session: a confirmation long
// past, which Confirmed takes before the session's start.
var appSessionReauthAt = time.Unix(0, 0)

// SignInForApp is SignInAs for an app acting for its person (Meshploy
// Cloud's): its session counts as never confirmed, so what asks a person to
// confirm it's them is not done by the app on its own.
func (s *AuthService) SignInForApp(ctx context.Context, userID uuid.UUID, client Client, jwtSecret string) (string, error) {
	sid, err := startConsoleSession(ctx, s.db, userID, client)
	if err != nil {
		return "", err
	}
	if err := s.db.WithContext(ctx).Model(&db.ConsoleSession{}).Where("id = ?", sid).Update("reauth_at", appSessionReauthAt).Error; err != nil {
		return "", err
	}
	return s.sessionToken(userID, sid, jwtSecret)
}

func (s *AuthService) signIn(ctx context.Context, userID uuid.UUID, client Client, jwtSecret string) (string, error) {
	sid, err := startConsoleSession(ctx, s.db, userID, client)
	if err != nil {
		return "", err
	}
	return s.sessionToken(userID, sid, jwtSecret)
}

// sessionToken is the token that carries the console session sid of userID.
func (s *AuthService) sessionToken(userID, sid uuid.UUID, jwtSecret string) (string, error) {
	token := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{
		"uid": userID.String(),
		"sid": sid.String(),
		"exp": time.Now().Add(ConsoleSessionTTL).Unix(),
	})
	return token.SignedString([]byte(jwtSecret))
}
