-- Index of the bot groups by network (openspec add-bot-groups, design.md, "Index decision"). The group
-- statement looks up the AS organisation of each group through it, and the asn filter of the bot list
-- uses its leading column. No row changes.
CREATE INDEX bots_asn_idx ON bots (asn, last_seen DESC, ip DESC);
