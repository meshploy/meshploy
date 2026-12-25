import { apiFetch } from "./core"

/** A sign-in to the console. `current` marks the one making the request. */
export interface ConsoleSession {
  id: string
  user_agent: string
  ip: string
  created_at: string
  last_seen_at: string
  current: boolean
}

export const auth = {
  /**
   * Public, and called before login. `setup_required` reports a gateway that
   * was installed but never given a domain - the console assumes one, so it is
   * gated on this rather than left to fail feature by feature.
   */
  status: () =>
    apiFetch<{ registration_open: boolean; setup_required: boolean }>(
      "/api/v1/auth/status"
    ),

  login: (email: string, password: string) =>
    apiFetch<{ token?: string; totp_required?: boolean; mfa_token?: string }>(
      "/api/v1/auth/login",
      { method: "POST", credentials: "include", body: JSON.stringify({ email, password }) }
    ),

  completeTOTPLogin: (mfaToken: string, code: string, trustDevice: boolean) =>
    apiFetch<{ token: string }>("/api/v1/auth/totp", {
      method: "POST",
      credentials: "include",
      body: JSON.stringify({ mfa_token: mfaToken, code, trust_device: trustDevice }),
    }),

  /**
   * `setupToken` gates the first registration on a server - the account created
   * there owns the instance. Omitted when the installer issued no token, which
   * is the case for development and for installs predating it.
   */
  register: (username: string, email: string, password: string, setupToken?: string) =>
    apiFetch<{ id: string; username: string; email: string }>(
      "/api/v1/auth/register",
      {
        method: "POST",
        body: JSON.stringify({
          username,
          email,
          password,
          ...(setupToken ? { setup_token: setupToken } : {}),
        }),
      }
    ),

  /**
   * Spends a one-time sign-in link, which an operator made for this person,
   * starting their console session. Public: the link's token is the proof.
   */
  spendSignInLink: (token: string) =>
    apiFetch<{ token: string }>("/api/v1/auth/sign-in-link", {
      method: "POST",
      body: JSON.stringify({ token }),
    }),

  /** Ends the console session making the request: signing out. */
  logout: (token: string) => apiFetch<void>("/api/v1/auth/logout", { method: "POST" }, token),

  /** Where you are signed in to the console. */
  sessions: (token: string) => apiFetch<ConsoleSession[]>("/api/v1/me/sessions", {}, token),

  revokeSession: (id: string, token: string) =>
    apiFetch<void>(`/api/v1/me/sessions/${encodeURIComponent(id)}`, { method: "DELETE" }, token),

  /** Signs out every console session but this one. */
  revokeOtherSessions: (token: string) =>
    apiFetch<{ ended: number }>("/api/v1/me/sessions", { method: "DELETE" }, token),

  /** Confirms it's you, for the actions that ask again: a code from the authenticator app with two-factor on, else the password. */
  reauth: (body: { password: string } | { code: string }, token: string) =>
    apiFetch<void>("/api/v1/me/reauth", { method: "POST", body: JSON.stringify(body) }, token),

  getMe: (token: string) =>
    apiFetch<{ id: string; username: string; email: string; totp_enabled: boolean }>(
      "/api/v1/me", {}, token
    ),

  changePassword: (currentPassword: string, newPassword: string, token: string) =>
    apiFetch<void>("/api/v1/me/password", {
      method: "PATCH",
      body: JSON.stringify({ current_password: currentPassword, new_password: newPassword }),
    }, token),

  /** Takes the password, so a session alone cannot enrol an authenticator. */
  setupTOTP: (password: string, token: string) =>
    apiFetch<{ otp_url: string; secret: string }>(
      "/api/v1/me/totp/setup", { method: "POST", body: JSON.stringify({ password }) }, token
    ),

  enableTOTP: (code: string, token: string) =>
    apiFetch<{ recovery_codes: string[] }>("/api/v1/me/totp/enable", {
      method: "POST",
      body: JSON.stringify({ code }),
    }, token),

  /** `code` is the authenticator's, or a recovery code. */
  disableTOTP: (code: string, token: string) =>
    apiFetch<void>("/api/v1/me/totp", {
      method: "DELETE",
      body: JSON.stringify({ code }),
    }, token),

  /** Every device trusted to skip the code asks for it again. */
  forgetTrustedDevices: (token: string) =>
    apiFetch<void>("/api/v1/me/trusted-devices", { method: "DELETE" }, token),

  completeRecoveryLogin: (mfaToken: string, recoveryCode: string) =>
    apiFetch<{ token: string }>("/api/v1/auth/recovery", {
      method: "POST",
      credentials: "include",
      body: JSON.stringify({ mfa_token: mfaToken, recovery_code: recoveryCode }),
    }),

  regenerateRecoveryCodes: (code: string, token: string) =>
    apiFetch<{ recovery_codes: string[] }>("/api/v1/me/recovery-codes/regenerate", {
      method: "POST",
      body: JSON.stringify({ code }),
    }, token),
}
