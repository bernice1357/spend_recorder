package record

// 單一記帳紀錄
type Record struct {
	ID           int64   `json:"id"`
	CategoryID   string  `json:"categoryId"`
	CategoryName string  `json:"categoryName"`
	CategoryIcon string  `json:"categoryIcon"`
	Tag          string  `json:"tag"`
	Note         string  `json:"note"`
	Amount       float64 `json:"amount"`
	Date         string  `json:"date"`
	CreatedAt    string  `json:"createdAt"`
	LineUserID   string  `json:"lineUserId"`
	// 這筆算誰的（尼／拿），統計依此拆分；新增時未指定則為記帳者本人。
	Owner string `json:"owner"`
	// 查詢時由白名單帶出的記帳者顯示名稱，寫入時忽略。
	RecorderName string `json:"recorderName"`
}

// 帳本的兩位使用者代號，tag 中同名的值代表由該人出錢。
const (
	PersonNi = "尼"
	PersonNa = "拿"
)

// 「給阿拿的錢」分類：尼還錢給拿，不算任何人的支出，只用於結算。
const RepaymentCategoryID = "for-anna"

func isPerson(value string) bool {
	return value == PersonNi || value == PersonNa
}

// 支出分類
type SpendCategory struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Icon string `json:"icon"`
}

// LINE 用戶白名單
type LineUserWhitelist struct {
	UserID      string `json:"userId"`
	DisplayName string `json:"displayName"`
	Person      string `json:"person"`
	CreatedAt   string `json:"createdAt"`
}
