// Command auth is passwordless sign-in with one-time codes by email or SMS.
//
//	POST /auth/otp/request   {"channel":"email"|"phone","destination":"..."}      -> 202
//	POST /auth/otp/verify    {"channel","destination","code","client"}            -> tokens
//	POST /auth/refresh       {"refresh_token"}                                    -> new tokens (rotation)
//	POST /auth/logout        Bearer + optional {"refresh_token"}                  -> 204
//	GET  /auth/me            Bearer                                               -> user
//	GET  /internal/users/{id}                 (X-Internal-Token)                  -> user
//	POST /internal/users/{id}/revoke          (X-Internal-Token)                  -> 204, signs the user out everywhere
//	POST /internal/users/{id}/role {"role"}   (X-Internal-Token)                  -> 204
//
// Events: "users.created" {user_id, email, phone} when a user signs in for
// the first time.
//
// Environment (in addition to the kit's):
//
//	JWT_SECRET               shared with services that verify tokens
//	ACCESS_TTL               access token lifetime (default 15m)
//	REFRESH_TTL              refresh token lifetime (default 720h)
//	OTP_CHANNELS             "email,phone" (default both)
//	OTP_TTL                  code lifetime (default 5m)
//	OTP_MAX_ATTEMPTS         wrong codes before the code is burned (default 5)
//	DEFAULT_ROLE             role of new users (default "user")
//	EMAIL_PROVIDER           log | resend (log is dev only)
//	RESEND_API_KEY, EMAIL_FROM
//	SMS_PROVIDER             log | webhook (log is dev only)
//	SMS_WEBHOOK_URL, SMS_WEBHOOK_TOKEN
package main

import (
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/omarmaarouf18/core-framework/kit/auth"
	"github.com/omarmaarouf18/core-framework/kit/auth/jwt"
	"github.com/omarmaarouf18/core-framework/kit/ratelimit"
	"github.com/omarmaarouf18/core-framework/kit/service"
)

func main() {
	service.Main("auth", setup, service.RequireMongo(), service.RequireRedis(), service.BehindGateway())
}

func setup(s *service.Service) error {
	a, err := build(s)
	if err != nil {
		return err
	}
	a.routes(s)
	return nil
}

// build reads configuration and wires the dependencies.
func build(s *service.Service) (*Auth, error) {
	env := s.Env
	cfg := Config{
		AccessTTL:   env.Duration("ACCESS_TTL", 15*time.Minute),
		RefreshTTL:  env.Duration("REFRESH_TTL", 30*24*time.Hour),
		OTPTTL:      env.Duration("OTP_TTL", 5*time.Minute),
		MaxAttempts: env.Int("OTP_MAX_ATTEMPTS", 5),
		DefaultRole: env.String("DEFAULT_ROLE", "user"),
		Channels:    env.List("OTP_CHANNELS", ChannelEmail, ChannelPhone),
	}
	for _, c := range cfg.Channels {
		if c != ChannelEmail && c != ChannelPhone {
			env.Check(errors.New("config: OTP_CHANNELS accepts only email and phone"))
		}
	}
	secret := env.Secret("JWT_SECRET") // also keys the OTP hashes (derived key)
	senders := map[string]Sender{}
	if slices.Contains(cfg.Channels, ChannelEmail) {
		senders[ChannelEmail] = emailSender(s)
	}
	if slices.Contains(cfg.Channels, ChannelPhone) {
		senders[ChannelPhone] = smsSender(s)
	}
	if err := env.Err(); err != nil {
		return nil, err
	}

	jwtm, err := jwt.New(jwt.Options{Secret: secret, Redis: s.Redis, AccessTTL: cfg.AccessTTL, Dev: s.Config.Dev, Logger: s.Log})
	if err != nil {
		return nil, err
	}
	var users UserStore = NewMemoryUsers()
	if s.Mongo != nil {
		mu, err := NewMongoUsers(s.Context(), s.Mongo)
		if err != nil {
			return nil, err
		}
		users = mu
	}
	var kv KV = NewMemoryKV()
	if s.Redis != nil {
		kv = NewRedisKV(s.Redis)
	}
	a := &Auth{
		cfg: cfg, jwt: jwtm, users: users, kv: kv, senders: senders,
		otpKey: deriveKey(secret, "otp"), log: s.Log, svc: s,
	}
	if s.Redis != nil {
		a.destLimiter = ratelimit.NewRateLimiter(s.Redis, 5, 15*time.Minute, "auth:otp:dest")
		a.ipLimiter = ratelimit.NewRateLimiter(s.Redis, 30, 15*time.Minute, "auth:otp:ip")
		a.lockout = ratelimit.NewAuthRateLimiter(s.Redis, "auth:otp:verify")
	}
	return a, nil
}

func (a *Auth) routes(s *service.Service) {
	jwtm := a.jwt
	user := auth.RequireUser(jwtm, auth.UserOptions{})
	internal := auth.InternalOnly(s.Config.InternalToken)
	s.HandleFunc("POST /auth/otp/request", a.requestOTP)
	s.HandleFunc("POST /auth/otp/verify", a.verifyOTP)
	s.HandleFunc("POST /auth/refresh", a.refresh)
	s.Handle("POST /auth/logout", user(http.HandlerFunc(a.logout)))
	s.Handle("GET /auth/me", user(http.HandlerFunc(a.me)))
	s.Handle("GET /internal/users/{id}", internal(http.HandlerFunc(a.internalUser)))
	s.Handle("POST /internal/users/{id}/revoke", internal(http.HandlerFunc(a.internalRevoke)))
	s.Handle("POST /internal/users/{id}/role", internal(http.HandlerFunc(a.internalRole)))
}
