package pricing

// SetBeforeApplyRatesHookForTest injects a callback between the DB snapshot query and its
// application so tests can exercise concurrent invalidation deterministically.
func (s *Service) SetBeforeApplyRatesHookForTest(fn func()) {
	s.mu.Lock()
	s.beforeApplyRates = fn
	s.mu.Unlock()
}
