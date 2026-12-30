package service

// PageBounds returns a safe half-open window over total items. A nonpositive
// page size preserves unpaged folder responses. Check the quotient before
// multiplying so even the largest client-supplied page cannot wrap an index.
func PageBounds(total, page, pageSize int) (start, end int) {
	if total <= 0 {
		return 0, 0
	}
	if pageSize <= 0 {
		return 0, total
	}
	offset := max(page, 1) - 1
	if offset > total/pageSize {
		return total, total
	}
	start = offset * pageSize
	return start, start + min(pageSize, total-start)
}
