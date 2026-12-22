-- Run read-only BEFORE rolling out the reservation to either service.
-- All counts must be zero. Also verify the external key directory separately.
SELECT 'directory incl. aliases' AS source, count(*) AS collisions
FROM partner_user_logins WHERE username ~* '^[[:space:]]*sa(-policy)?:'
UNION ALL
SELECT 'legacy policy subjects', count(*) FROM policy_subjects
WHERE external_id ~* '^[[:space:]]*sa(-policy)?:' AND source <> 'service_account'
UNION ALL
SELECT 'historical billing logins', count(*) FROM user_month_spend
WHERE username ~* '^[[:space:]]*sa(-policy)?:';
