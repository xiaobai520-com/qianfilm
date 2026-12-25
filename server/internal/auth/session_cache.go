package auth

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"qianfilm/internal/apperr"
	"qianfilm/internal/model"
)

const (
	accountCacheTTL = time.Minute
	authRedisBudget = 200 * time.Millisecond
)

const (
	accountKeyPrefix = "qianfilm:auth:account:"
	sessionKeyPrefix = "qianfilm:auth:session:"
)

// cachedAccount contains the fields used by authenticated handlers. Password
// hashes, salts and raw session tokens are not part of this representation.
type cachedAccount struct {
	ID           string
	Username     string
	DisplayName  string
	Avatar       string
	Bio          string
	Phone        string
	WechatOpenID string
	BonnieSub    *string
	BonnieWallet bool
	CreatedAt    time.Time
	Sessions     map[string]cachedSession
}

type cachedSession struct {
	CSRF      string
	MiniAppID string
	ExpiresAt time.Time
}

func (a cachedAccount) user() *model.User {
	return &model.User{ID: a.ID, Username: a.Username, DisplayName: a.DisplayName,
		Avatar: a.Avatar, Bio: a.Bio, Phone: a.Phone, WechatOpenID: a.WechatOpenID,
		BonnieSub: a.BonnieSub, BonnieWallet: a.BonnieWallet, CreatedAt: a.CreatedAt}
}

// SetRedis is called once before serving requests. A nil client uses the SQL
// authentication path and the process-local login limiter.
func (s *Service) SetRedis(client *redis.Client) { s.redis = client }

func (s *Service) resolveSession(ctx context.Context, tokenHash string) (cachedSession, *model.User) {
	if s.redis == nil {
		return s.resolveSessionFromDB(ctx, tokenHash)
	}
	// The token key only locates the account. A token must still be present in
	// that account's current session set, including after logout or pruning.
	redisCtx, cancel := context.WithTimeout(ctx, authRedisBudget)
	userID, err := s.redis.Get(redisCtx, sessionKeyPrefix+tokenHash).Result()
	cancel()
	if errors.Is(err, redis.Nil) {
		var row model.Session
		if err := s.db.WithContext(ctx).Select("user_id").Where("token_hash = ? AND expires_at > ?", tokenHash, time.Now()).Take(&row).Error; err != nil {
			return cachedSession{}, nil
		}
		return s.resolveAccount(ctx, row.UserID, tokenHash)
	}
	if err != nil {
		return s.resolveSessionFromDB(ctx, tokenHash)
	}

	redisCtx, cancel = context.WithTimeout(ctx, authRedisBudget)
	raw, err := s.redis.Get(redisCtx, accountKeyPrefix+userID).Bytes()
	cancel()
	var account cachedAccount
	if err == nil && json.Unmarshal(raw, &account) == nil && account.ID == userID && account.Sessions != nil {
		return account.resolve(tokenHash)
	}
	if err != nil && !errors.Is(err, redis.Nil) {
		return s.resolveSessionFromDB(ctx, tokenHash)
	}

	return s.resolveAccount(ctx, userID, tokenHash)
}

func (s *Service) resolveAccount(ctx context.Context, userID, tokenHash string) (cachedSession, *model.User) {
	account, err := s.loadAccount(ctx, userID)
	if err != nil {
		return cachedSession{}, nil
	}
	return account.resolve(tokenHash)
}

func (a cachedAccount) resolve(tokenHash string) (cachedSession, *model.User) {
	session, ok := a.Sessions[tokenHash]
	if !ok || !time.Now().Before(session.ExpiresAt) {
		return cachedSession{}, nil
	}
	return session, a.user()
}

func (s *Service) resolveSessionFromDB(ctx context.Context, tokenHash string) (cachedSession, *model.User) {
	var session model.Session
	if err := s.db.WithContext(ctx).Where("token_hash = ? AND expires_at > ?", tokenHash, time.Now()).Take(&session).Error; err != nil {
		return cachedSession{}, nil
	}
	var user model.User
	if err := s.db.WithContext(ctx).Where("id = ? AND disabled = ?", session.UserID, false).Take(&user).Error; err != nil {
		return cachedSession{}, nil
	}
	return cachedSession{CSRF: session.CSRF, MiniAppID: session.MiniAppID, ExpiresAt: session.ExpiresAt}, &user
}

func (s *Service) loadAccount(ctx context.Context, userID string) (cachedAccount, error) {
	var account cachedAccount
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// Use the same user row lock as account writes. A cache miss cannot
		// refill the old profile or sessions while a revocation is committing.
		var user model.User
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Select("id", "username", "display_name", "avatar", "bio", "phone", "wechat_open_id", "bonnie_sub", "bonnie_wallet", "created_at").
			Where("id = ? AND disabled = ?", userID, false).Take(&user).Error; err != nil {
			return err
		}
		var sessions []model.Session
		if err := tx.Where("user_id = ? AND expires_at > ?", userID, time.Now()).Find(&sessions).Error; err != nil {
			return err
		}
		account = cachedAccount{ID: user.ID, Username: user.Username, DisplayName: user.DisplayName,
			Avatar: user.Avatar, Bio: user.Bio, Phone: user.Phone, WechatOpenID: user.WechatOpenID,
			BonnieSub: user.BonnieSub, BonnieWallet: user.BonnieWallet, CreatedAt: user.CreatedAt,
			Sessions: make(map[string]cachedSession, len(sessions))}
		for _, row := range sessions {
			account.Sessions[row.TokenHash] = cachedSession{CSRF: row.CSRF, MiniAppID: row.MiniAppID, ExpiresAt: row.ExpiresAt}
		}
		raw, err := json.Marshal(account)
		if err != nil {
			return err
		}
		redisCtx, cancel := context.WithTimeout(ctx, authRedisBudget)
		defer cancel()
		key := accountKeyPrefix + userID
		_ = s.redis.Watch(redisCtx, func(watch *redis.Tx) error {
			_, err := watch.TxPipelined(redisCtx, func(pipe redis.Pipeliner) error {
				pipe.Set(redisCtx, key, raw, accountCacheTTL)
				for hash, session := range account.Sessions {
					if ttl := min(accountCacheTTL, time.Until(session.ExpiresAt)); ttl > 0 {
						pipe.Set(redisCtx, sessionKeyPrefix+hash, userID, ttl)
					}
				}
				return nil
			})
			return err
		}, key)
		return nil
	})
	return account, err
}

// UpdateAccount coordinates changes to users and their sessions with cache
// invalidation. The write rolls back if the shared cache cannot be invalidated.
func (s *Service) UpdateAccount(ctx context.Context, userID string, update func(*gorm.DB) error) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var user model.User
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Select("id").Where("id = ?", userID).Take(&user).Error; err != nil {
			return err
		}
		if err := update(tx); err != nil {
			return err
		}
		return s.invalidateAccount(ctx, userID)
	})
}

// Called with the SQL user row locked, before committing changes to that account.
func (s *Service) invalidateAccount(ctx context.Context, userID string) error {
	if s.redis == nil {
		return nil
	}
	redisCtx, cancel := context.WithTimeout(ctx, authRedisBudget)
	defer cancel()
	// Set a marker even for an empty cache so an in-flight WATCH is invalidated.
	if err := s.redis.Set(redisCtx, accountKeyPrefix+userID, "{}", accountCacheTTL).Err(); err != nil {
		return apperr.WithStatus(http.StatusServiceUnavailable, "会话缓存暂不可用，请稍后重试")
	}
	return nil
}
