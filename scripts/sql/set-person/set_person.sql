-- 執行 migration 004 後使用：指定白名單上每個 userId 是「尼」還是「拿」，並補齊紀錄的 owner。
-- 在伺服器上把 尼_ID / 拿_ID 換成實際的 userId 再執行；不要把真實 userId commit 進 Git。
-- userId 可在 LINE Developers 該頻道的 Basic settings →「Your user ID」查到（每個 provider 不同）。
BEGIN;

UPDATE lineUserWhitelist SET person = '尼' WHERE user_id = '尼_ID';
UPDATE lineUserWhitelist SET person = '拿' WHERE user_id = '拿_ID';

-- migration 004 已依 tag 補好幫對方出錢的紀錄；其餘（沒有 tag 或 🏠）算記帳者自己的。
UPDATE records
SET owner = (SELECT w.person FROM lineUserWhitelist w WHERE w.user_id = records.line_user_id)
WHERE owner = ''
  AND EXISTS (SELECT 1 FROM lineUserWhitelist w WHERE w.user_id = records.line_user_id AND w.person <> '');

-- 確認結果：兩列都要有 person；owner 不應該有空白
SELECT user_id, display_name, person FROM lineUserWhitelist;
SELECT owner, COUNT(*) AS record_count FROM records GROUP BY owner;

COMMIT;
