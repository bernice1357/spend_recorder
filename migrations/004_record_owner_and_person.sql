-- 適用於已執行 003 的資料庫；執行前先備份，本檔不可重複執行。
-- person：白名單使用者是「尼」還是「拿」，用來決定新紀錄預設算誰的。
-- owner：這筆紀錄算誰的（尼／拿），統計依此拆分，與記帳者（line_user_id）無關。
-- 執行本檔後，還要執行 scripts/sql/set-person/set_person.sql 指定每個 userId 是誰，並補齊其餘紀錄的 owner。
BEGIN IMMEDIATE;

ALTER TABLE lineUserWhitelist ADD COLUMN person TEXT NOT NULL DEFAULT '';
ALTER TABLE records ADD COLUMN owner TEXT NOT NULL DEFAULT '';

-- tag 只在幫對方出錢時使用：tag 拿＝拿幫尼付，算尼的；tag 尼＝尼幫拿付，算拿的。
-- 舊紀錄的 tag 可能是逗號分隔（例如「尼,午餐」），比對其中任一個完全相符。
UPDATE records SET owner = '尼' WHERE instr(',' || tag || ',', ',拿,') > 0;
UPDATE records SET owner = '拿' WHERE owner = '' AND instr(',' || tag || ',', ',尼,') > 0;

COMMIT;
