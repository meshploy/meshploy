package handler

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"
	"github.com/meshploy/packages/db"
	"github.com/meshploy/packages/server/middleware"
	svc "github.com/meshploy/packages/server/service"
)

// --- Input / Output types ---

type RegisterInput struct {
	Body struct {
		Username string `json:"username" minLength:"3" maxLength:"50"`
		Email    string `json:"email" format:"email"`
		Password string `json:"password" minLength:"8"`
		// SetupToken claims a server that has no owner yet. Required only for
		// the first registration, and only when the installer issued one.
		SetupToken string `json:"setup_token,omitempty"`
	}
}

type RegisterOutput struct {
	Body *db.User
}

// ClientHeaders are where a sign-in comes from, as the session list shows it.
// The edge sets X-Forwarded-For to the address it accepted the connection
// from, so a browser cannot choose what is recorded.
type ClientHeaders struct {
	UserAgent     string `header:"User-Agent"`
	XRealIP       string `header:"X-Real-IP"`
	XForwardedFor string `header:"X-Forwarded-For"`
}

func (c ClientHeaders) client() svc.Client {
	ip := strings.TrimSpace(c.XRealIP)
	if ip == "" {
		ip, _, _ = strings.Cut(c.XForwardedFor, ",")
		ip = strings.TrimSpace(ip)
	}
	return svc.Client{UserAgent: c.UserAgent, IP: ip}
}

// SignInAs starts a console session for a person an edition has identified
// another way, such as a one-time link it issued, and returns the session's
// token. Call it only once that proof is checked: it checks nothing itself.
func (h *Handler) SignInAs(ctx context.Context, userID uuid.UUID, c ClientHeaders) (string, error) {
	return h.svc.Auth.SignInAs(ctx, userID, c.client(), h.cfg.JWTSecret)
}

type LoginInput struct {
	ClientHeaders
	Cookie string `header:"Cookie"`
	Body   struct {
		Email    string `json:"email" format:"email"`
		Password string `json:"password"`
	}
}

type LoginOutput struct {
	Body struct {
		Token        string `json:"token,omitempty"`
		TOTPRequired bool   `json:"totp_required,omitempty"`
		MFAToken     string `json:"mfa_token,omitempty"`
	}
}

type CompleteTOTPLoginInput struct {
	ClientHeaders
	Body struct {
		MFAToken    string `json:"mfa_token" minLength:"1"`
		Code        string `json:"code" minLength:"6" maxLength:"6"`
		TrustDevice bool   `json:"trust_device,omitempty"`
	}
}

type CompleteTOTPLoginOutput struct {
	SetCookie string `header:"Set-Cookie"`
	Body      struct {
		Token string `json:"token"`
	}
}

type GetMeOutput struct {
	Body *db.User
}

type ChangePasswordInput struct {
	Body struct {
		CurrentPassword string `json:"current_password" minLength:"1"`
		NewPassword     string `json:"new_password" minLength:"8"`
	}
}

type SetupTOTPInput struct {
	hostInput
	Body struct {
		Password string `json:"password" minLength:"1"`
	}
}

type SetupTOTPOutput struct {
	Body struct {
		OTPURL string `json:"otp_url"`
		Secret string `json:"secret"`
	}
}

type EnableTOTPInput struct {
	Body struct {
		Code string `json:"code" minLength:"6" maxLength:"6"`
	}
}

type EnableTOTPOutput struct {
	Body struct {
		RecoveryCodes []string `json:"recovery_codes"`
	}
}

type DisableTOTPInput struct {
	Body struct {
		Code string `json:"code" minLength:"6" maxLength:"32" doc:"The current TOTP code, or a recovery code"`
	}
}

type CompleteRecoveryLoginInput struct {
	ClientHeaders
	Body struct {
		MFAToken     string `json:"mfa_token" minLength:"1"`
		RecoveryCode string `json:"recovery_code" minLength:"1"`
	}
}

type RegenerateRecoveryCodesInput struct {
	Body struct {
		Code string `json:"code" minLength:"6" maxLength:"6"`
	}
}

type RegenerateRecoveryCodesOutput struct {
	Body struct {
		RecoveryCodes []string `json:"recovery_codes"`
	}
}

// --- Route registration ---

func (h *Handler) registerAuthRoutes(api huma.API) {
	const tag = "Auth"

	huma.Register(api, huma.Operation{
		OperationID: "auth-status",
		Method:      http.MethodGet,
		Path:        "/api/v1/auth/status",
		Summary:     "Check whether registration is open (no users exist yet)",
		Tags:        []string{tag},
	}, h.AuthStatus)

	huma.Register(api, huma.Operation{
		OperationID: "register",
		Method:      http.MethodPost,
		Path:        "/api/v1/auth/register",
		Summary:     "Register a new user",
		Tags:        []string{tag},
	}, h.RegisterUser)

	huma.Register(api, huma.Operation{
		OperationID: "login",
		Method:      http.MethodPost,
		Path:        "/api/v1/auth/login",
		Summary:     "Login and receive a JWT",
		Tags:        []string{tag},
	}, h.Login)

	huma.Register(api, huma.Operation{
		OperationID: "complete-totp-login",
		Method:      http.MethodPost,
		Path:        "/api/v1/auth/totp",
		Summary:     "Complete login with TOTP code",
		Tags:        []string{tag},
	}, func(ctx context.Context, in *CompleteTOTPLoginInput) (*CompleteTOTPLoginOutput, error) {
		result, err := h.svc.Auth.CompleteTOTPLogin(ctx, in.Body.MFAToken, in.Body.Code, h.cfg.JWTSecret, in.Body.TrustDevice, in.client())
		if err != nil {
			return nil, tooManyOr(err, huma.Error401Unauthorized)
		}
		out := &CompleteTOTPLoginOutput{}
		out.Body.Token = result.Token
		if result.DeviceToken != "" {
			out.SetCookie = deviceCookie(result.DeviceToken, strings.HasPrefix(h.cfg.APIBaseURL, "https://"))
		}
		return out, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "complete-recovery-login",
		Method:      http.MethodPost,
		Path:        "/api/v1/auth/recovery",
		Summary:     "Complete login with a one-time recovery code",
		Tags:        []string{tag},
	}, func(ctx context.Context, in *CompleteRecoveryLoginInput) (*CompleteTOTPLoginOutput, error) {
		result, err := h.svc.Auth.CompleteRecoveryLogin(ctx, in.Body.MFAToken, in.Body.RecoveryCode, h.cfg.JWTSecret, in.client())
		if err != nil {
			return nil, tooManyOr(err, huma.Error401Unauthorized)
		}
		out := &CompleteTOTPLoginOutput{}
		out.Body.Token = result.Token
		return out, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "get-me",
		Method:      http.MethodGet,
		Path:        "/api/v1/me",
		Summary:     "Get current user",
		Tags:        []string{tag},
		Security:    []map[string][]string{{"bearer": {}}},
	}, func(ctx context.Context, _ *struct{}) (*GetMeOutput, error) {
		userID, err := requireUser(ctx)
		if err != nil {
			return nil, err
		}
		me, err := h.svc.Auth.GetMe(ctx, userID)
		if err != nil {
			return nil, huma.Error404NotFound("user not found")
		}
		return &GetMeOutput{Body: me}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "change-password",
		Method:      http.MethodPatch,
		Path:        "/api/v1/me/password",
		Summary:     "Change current user password",
		Tags:        []string{tag},
		Security:    []map[string][]string{{"bearer": {}}},
	}, func(ctx context.Context, in *ChangePasswordInput) (*struct{}, error) {
		userID, err := requireUser(ctx)
		if err != nil {
			return nil, err
		}
		if err := h.svc.Auth.ChangePassword(ctx, userID, in.Body.CurrentPassword, in.Body.NewPassword, middleware.SessionFromContext(ctx)); err != nil {
			return nil, tooManyOr(err, huma.Error422UnprocessableEntity)
		}
		return nil, nil
	})

	huma.Register(api, huma.Operation{
		OperationID:   "setup-totp",
		Method:        http.MethodPost,
		Path:          "/api/v1/me/totp/setup",
		Summary:       "Generate a new TOTP secret (not yet enabled)",
		Tags:          []string{tag},
		Security:      []map[string][]string{{"bearer": {}}},
		DefaultStatus: http.StatusCreated,
	}, func(ctx context.Context, in *SetupTOTPInput) (*SetupTOTPOutput, error) {
		userID, err := requireUser(ctx)
		if err != nil {
			return nil, err
		}
		// Listed under the brand of the console it was set up in.
		otpURL, secret, err := h.svc.Auth.SetupTOTP(ctx, userID, in.Body.Password, h.svc.Brands.ForHost(ctx, in.host).Name)
		if err != nil {
			return nil, tooManyOr(err, huma.Error422UnprocessableEntity)
		}
		out := &SetupTOTPOutput{}
		out.Body.OTPURL = otpURL
		out.Body.Secret = secret
		return out, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "enable-totp",
		Method:      http.MethodPost,
		Path:        "/api/v1/me/totp/enable",
		Summary:     "Verify TOTP code and enable 2FA",
		Tags:        []string{tag},
		Security:    []map[string][]string{{"bearer": {}}},
	}, func(ctx context.Context, in *EnableTOTPInput) (*EnableTOTPOutput, error) {
		userID, err := requireUser(ctx)
		if err != nil {
			return nil, err
		}
		codes, err := h.svc.Auth.VerifyAndEnableTOTP(ctx, userID, in.Body.Code)
		if err != nil {
			return nil, tooManyOr(err, huma.Error400BadRequest)
		}
		out := &EnableTOTPOutput{}
		out.Body.RecoveryCodes = codes
		return out, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "regenerate-recovery-codes",
		Method:      http.MethodPost,
		Path:        "/api/v1/me/recovery-codes/regenerate",
		Summary:     "Regenerate 2FA recovery codes (requires current TOTP code)",
		Tags:        []string{tag},
		Security:    []map[string][]string{{"bearer": {}}},
	}, func(ctx context.Context, in *RegenerateRecoveryCodesInput) (*RegenerateRecoveryCodesOutput, error) {
		userID, err := requireUser(ctx)
		if err != nil {
			return nil, err
		}
		codes, err := h.svc.Auth.RegenerateRecoveryCodes(ctx, userID, in.Body.Code)
		if err != nil {
			return nil, tooManyOr(err, huma.Error400BadRequest)
		}
		out := &RegenerateRecoveryCodesOutput{}
		out.Body.RecoveryCodes = codes
		return out, nil
	})

	huma.Register(api, huma.Operation{
		OperationID:   "disable-totp",
		Method:        http.MethodDelete,
		Path:          "/api/v1/me/totp",
		Summary:       "Disable 2FA (requires current TOTP code or a recovery code)",
		Tags:          []string{tag},
		Security:      []map[string][]string{{"bearer": {}}},
		DefaultStatus: http.StatusNoContent,
	}, func(ctx context.Context, in *DisableTOTPInput) (*struct{}, error) {
		userID, err := requireUser(ctx)
		if err != nil {
			return nil, err
		}
		if err := h.svc.Auth.DisableTOTP(ctx, userID, in.Body.Code, middleware.SessionFromContext(ctx)); err != nil {
			return nil, tooManyOr(err, huma.Error400BadRequest)
		}
		return &struct{}{}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID:   "forget-trusted-devices",
		Method:        http.MethodDelete,
		Path:          "/api/v1/me/trusted-devices",
		Summary:       "Forget every device trusted to skip the 2FA code",
		Tags:          []string{tag},
		Security:      []map[string][]string{{"bearer": {}}},
		DefaultStatus: http.StatusNoContent,
	}, func(ctx context.Context, _ *struct{}) (*struct{}, error) {
		userID, err := requireUser(ctx)
		if err != nil {
			return nil, err
		}
		return nil, h.svc.Auth.ForgetTrustedDevices(ctx, userID)
	})
}

// tooManyOr answers 429 for one try too many, and otherwise as the route does.
func tooManyOr(err error, otherwise func(string, ...error) huma.StatusError) error {
	if errors.Is(err, svc.ErrTooManyAttempts) {
		return huma.Error429TooManyRequests(err.Error())
	}
	return otherwise(err.Error())
}

// --- Handlers ---

type AuthStatusOutput struct {
	Body struct {
		RegistrationOpen bool `json:"registration_open"`
		// SetupRequired reports a gateway whose install never finished. The
		// console assumes a domain - every template needs one for its
		// subdomain, and a worker cannot join without Headscale's server_url --
		// so it is gated on this rather than left to error feature by feature.
		SetupRequired bool `json:"setup_required"`
	}
}

func (h *Handler) AuthStatus(ctx context.Context, _ *struct{}) (*AuthStatusOutput, error) {
	open, err := h.svc.Auth.RegistrationOpen(ctx)
	if err != nil {
		return nil, err
	}
	out := &AuthStatusOutput{}
	out.Body.RegistrationOpen = open
	if h.cfg != nil {
		out.Body.SetupRequired = setupRequired(
			h.cfg.Domain, h.cfg.PublicIP, h.cfg.GatewayIP, h.cfg.GatewayHostname)
	}
	return out, nil
}

// setupRequired reports a gateway that was installed but never given a domain.
//
// The test is deliberately not "DOMAIN is empty". DOMAIN is optional, absent
// from .env.example, and unset on every developer's machine - gating on it
// alone would lock local development out of the console the gate is meant to
// protect.
//
// What marks a gateway is the rest of the seeding install.sh writes: a public
// IP, a mesh IP, a hostname. A machine carrying those but no domain is a
// half-configured gateway, which is exactly the state browser-first setup
// exists to recover. A machine carrying none of them is somebody's laptop.
func setupRequired(domain, publicIP, gatewayIP, gatewayHostname string) bool {
	if domain != "" {
		return false
	}
	return publicIP != "" || gatewayIP != "" || gatewayHostname != ""
}

func (h *Handler) RegisterUser(ctx context.Context, input *RegisterInput) (*RegisterOutput, error) {
	user, err := h.svc.Auth.Register(ctx, svc.RegisterInput{
		Username:   input.Body.Username,
		Email:      input.Body.Email,
		Password:   input.Body.Password,
		SetupToken: input.Body.SetupToken,
	})
	if err != nil {
		// Distinguish the reasons. Reporting a rejected setup token as a
		// duplicate email would send the operator looking for an account that
		// does not exist.
		switch {
		case errors.Is(err, svc.ErrInvalidSetupToken):
			return nil, huma.Error403Forbidden(err.Error())
		case errors.Is(err, svc.ErrRegistrationClosed):
			return nil, huma.Error409Conflict(err.Error())
		default:
			return nil, huma.Error409Conflict("username or email already exists")
		}
	}
	return &RegisterOutput{Body: user}, nil
}

func (h *Handler) Login(ctx context.Context, input *LoginInput) (*LoginOutput, error) {
	result, err := h.svc.Auth.Login(ctx, svc.LoginInput{
		Email:       input.Body.Email,
		Password:    input.Body.Password,
		DeviceToken: extractCookie(input.Cookie, "meshploy_device_token"),
		Client:      input.client(),
	}, h.cfg.JWTSecret)
	if errors.Is(err, svc.ErrTooManyAttempts) {
		return nil, huma.Error429TooManyRequests(err.Error())
	}
	if err != nil {
		return nil, huma.Error401Unauthorized("invalid credentials")
	}
	out := &LoginOutput{}
	out.Body.Token = result.Token
	out.Body.TOTPRequired = result.TOTPRequired
	out.Body.MFAToken = result.MFAToken
	return out, nil
}

// extractCookie parses a raw Cookie header string and returns the named cookie value.
func extractCookie(rawCookie, name string) string {
	h := http.Header{"Cookie": []string{rawCookie}}
	r := &http.Request{Header: h}
	c, err := r.Cookie(name)
	if err != nil {
		return ""
	}
	return c.Value
}

// deviceCookie builds the Set-Cookie header value for a trusted device token.
func deviceCookie(token string, secure bool) string {
	c := &http.Cookie{
		Name:     "meshploy_device_token",
		Value:    token,
		Path:     "/api/v1/auth/login",
		MaxAge:   30 * 24 * 60 * 60,
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
		Secure:   secure,
	}
	return c.String()
}

func truncate(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max]
}
