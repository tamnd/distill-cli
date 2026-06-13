package cli

// mapFetchErr converts library errors to ExitErrors with the right exit code.
func mapFetchErr(err error) error {
	if err == nil {
		return nil
	}
	return codeError(exitError, err)
}
