package db

// ExpireSession revokes only the captured, still-active login. A delayed 401
// from another account or an older token cannot log a newly signed-in user out.
func (d *Database) ExpireSession(userID, host, token string) (bool, error) {
	if userID == "" || host == "" || token == "" {
		return false, nil
	}
	result, err := d.db.Exec(`UPDATE users SET token='',is_active=0 WHERE _id=? AND host=? AND token=? AND is_active=1`, userID, host, token)
	if err != nil {
		return false, err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return false, err
	}
	if count > 0 && d.GetCurrentUserID() == userID {
		d.SetCurrentUser("")
	}
	return count > 0, nil
}
