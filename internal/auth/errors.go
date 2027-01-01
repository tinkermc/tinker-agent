package auth

import "errors"

var (
	ErrInvalidCredentials = errors.New("invalid username or password")
	ErrTooManyAttempts    = errors.New("too many failed login attempts; try again in a few minutes")
	ErrUserNotFound       = errors.New("user not found")
	ErrRoleNotFound       = errors.New("role not found")
	ErrUserExists         = errors.New("a user with that username already exists")
	ErrRoleExists         = errors.New("a role with that name already exists")
	ErrInvalidUsername    = errors.New("username must be 3-32 characters using letters, numbers, dots, dashes, or underscores")
	ErrPasswordTooShort   = errors.New("password must be at least 8 characters")
	ErrPasswordTooLong    = errors.New("password is too long")
	ErrInvalidPassword    = errors.New("current password is wrong")
	ErrInvalidRoleName    = errors.New("role name must be 1-40 characters")
	ErrInvalidColor       = errors.New("unknown badge color")
	ErrInvalidPermission  = errors.New("unknown permission")
	ErrRoleLocked         = errors.New("built-in roles cannot be edited or deleted")
	ErrForbidden          = errors.New("you can't manage a role or user higher than your own")
	ErrCannotGrant        = errors.New("you can't grant permissions you don't have")
	ErrLastAdministrator  = errors.New("at least one enabled administrator is required")
	ErrInvalidExpiry      = errors.New("session expiry must be between 0 and 10 years")
	ErrInvalidSession     = errors.New("invalid or expired session")
	ErrSelfModification   = errors.New("you can't disable or delete your own user")
	ErrNoRoomBelow        = errors.New("there is no role position below your highest role")
	ErrInvalidRequest     = errors.New("invalid request")
)
