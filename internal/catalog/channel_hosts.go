package catalog

import "context"

// ChannelHosts counts eligible catalogue hosts, not accounts or streams.
// The roster reports verified providers separately. Distinct hosts may still
// share an upstream. Keep this join off the tuner and scheduler read paths.
func (s *Store) ChannelHosts(ctx context.Context, profile string) (map[string]int, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT m.channel_id, count(DISTINCT a.rate_key)
		FROM channels c JOIN output_profiles p ON p.id=c.profile_id
		JOIN mappings m ON m.channel_id=c.id
		JOIN streams s ON s.id=m.stream_id JOIN accounts a ON a.id=s.account_id
		WHERE (?='' OR c.profile_id=?) AND a.rate_key<>'' AND a.connection_limit>a.external_connections
		AND (? OR json_extract(p.extensions,'$.preferred_height')=2160 OR NOT is_uhd(s.name))
		AND `+eligibleMapping+` GROUP BY m.channel_id`, profile, profile, s.UHDAllowed())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	counts := make(map[string]int)
	for rows.Next() {
		var id string
		var count int
		if err := rows.Scan(&id, &count); err != nil {
			return nil, err
		}
		counts[id] = count
	}
	return counts, rows.Err()
}
