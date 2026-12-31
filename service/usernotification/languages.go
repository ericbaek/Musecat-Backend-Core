package usernotification

import "fmt"

type Copy struct{ Segment, Feed, Question, Achievement, Comment, Answer, Reply, Mention, Like, AchComment, Beta, BetaBody, NewMessage, MessageBody, Inquiry, Test, TestBody, Setup, SetupBody, Report, Created, Fixed, Broken, Wrong, Restored, RestoredBody string }

var localized = map[string]Copy{
	"zh-Hans": {Segment: "cn",
		Feed:         "动态",
		Question:     "提问",
		Achievement:  "成绩",
		Comment:      "评论了你的帖子。",
		Answer:       "回答了你的问题。",
		Reply:        "回复了你的评论。",
		Mention:      "在帖子中提到了你。",
		Like:         "赞了你的成绩。",
		AchComment:   "评论了你的成绩。",
		Beta:         "你已达到 15 级",
		BetaBody:     "现在可以登记参加 Musecat 应用测试了。",
		NewMessage:   "新消息",
		MessageBody:  "你有一条新消息",
		Inquiry:      "你的咨询有新回复",
		Test:         "Musecat 测试通知",
		TestBody:     "此设备可以接收 Musecat 通知。",
		Setup:        "设置管理面板",
		SetupBody:    "设置公告、故障报告、咨询和通知。",
		Report:       "你的故障报告有新反馈",
		Created:      "你的游戏厅收到新故障报告",
		Fixed:        "已修复",
		Broken:       "仍有故障",
		Wrong:        "报告有误",
		Restored:     "游戏 NET 网站已恢复访问",
		RestoredBody: "maimai DX NET 和 CHUNITHM-NET 已不再显示维护通知。"},
	"zh-Hant": {Segment: "tw",
		Feed:         "動態",
		Question:     "提問",
		Achievement:  "成績",
		Comment:      "留言回應了你的貼文。",
		Answer:       "回答了你的問題。",
		Reply:        "回覆了你的留言。",
		Mention:      "在貼文中提到了你。",
		Like:         "對你的成績按讚。",
		AchComment:   "留言回應了你的成績。",
		Beta:         "你已達到 15 級",
		BetaBody:     "現在可以登記參加 Musecat 應用程式測試了。",
		NewMessage:   "新訊息",
		MessageBody:  "你有一則新訊息",
		Inquiry:      "你的詢問有新回覆",
		Test:         "Musecat 測試通知",
		TestBody:     "此裝置可接收 Musecat 通知。",
		Setup:        "設定管理面板",
		SetupBody:    "設定公告、故障回報、詢問和通知。",
		Report:       "你的故障回報有新回應",
		Created:      "你的遊樂場收到新故障回報",
		Fixed:        "已修復",
		Broken:       "仍有故障",
		Wrong:        "回報有誤",
		Restored:     "遊戲 NET 網站已恢復連線",
		RestoredBody: "maimai DX NET 和 CHUNITHM-NET 已不再顯示維護通知。"},
	"vi": {Segment: "vi",
		Feed:         "Bảng tin",
		Question:     "Câu hỏi",
		Achievement:  "Thành tích",
		Comment:      " đã bình luận về bài viết của bạn.",
		Answer:       " đã trả lời câu hỏi của bạn.",
		Reply:        " đã trả lời bình luận của bạn.",
		Mention:      " đã nhắc đến bạn trong bài viết.",
		Like:         " đã thích thành tích của bạn.",
		AchComment:   " đã bình luận về thành tích của bạn.",
		Beta:         "Bạn đã đạt cấp 15",
		BetaBody:     "Bạn có thể đăng ký quan tâm đến bản beta của ứng dụng Musecat.",
		NewMessage:   "Tin nhắn mới",
		MessageBody:  "Bạn có tin nhắn mới",
		Inquiry:      "Yêu cầu của bạn đã được phản hồi",
		Test:         "Thông báo thử của Musecat",
		TestBody:     "Thiết bị này có thể nhận thông báo từ Musecat.",
		Setup:        "Thiết lập trang quản trị",
		SetupBody:    "Thiết lập thông báo, báo lỗi, yêu cầu và lời nhắc.",
		Report:       "Có phản hồi mới cho báo cáo sự cố của bạn",
		Created:      "Có báo cáo sự cố mới tại tiệm của bạn",
		Fixed:        "Đã sửa",
		Broken:       "Vẫn bị hỏng",
		Wrong:        "Báo cáo sai",
		Restored:     "Đã khôi phục truy cập Game NET",
		RestoredBody: "maimai DX NET và CHUNITHM-NET không còn hiển thị thông báo bảo trì."},
	"id": {Segment: "id",
		Feed:         "Kabar",
		Question:     "Pertanyaan",
		Achievement:  "Pencapaian",
		Comment:      " mengomentari postinganmu.",
		Answer:       " menjawab pertanyaanmu.",
		Reply:        " membalas komentarmu.",
		Mention:      " menyebutmu dalam postingan.",
		Like:         " menyukai pencapaianmu.",
		AchComment:   " mengomentari pencapaianmu.",
		Beta:         "Kamu mencapai level 15",
		BetaBody:     "Kini kamu bisa mendaftarkan minat untuk mencoba aplikasi beta Musecat.",
		NewMessage:   "Pesan baru",
		MessageBody:  "Ada pesan baru untukmu",
		Inquiry:      "Ada balasan baru untuk pertanyaanmu",
		Test:         "Notifikasi uji Musecat",
		TestBody:     "Perangkat ini dapat menerima notifikasi Musecat.",
		Setup:        "Siapkan dasbor admin",
		SetupBody:    "Atur pengumuman, laporan kerusakan, pertanyaan, dan notifikasi.",
		Report:       "Tanggapan baru untuk laporan kerusakanmu",
		Created:      "Laporan kerusakan baru di arkademu",
		Fixed:        "Sudah diperbaiki",
		Broken:       "Masih rusak",
		Wrong:        "Laporan keliru",
		Restored:     "Akses web Game NET sudah pulih",
		RestoredBody: "Pemberitahuan pemeliharaan di maimai DX NET dan CHUNITHM-NET sudah tidak muncul."},
}

func Language(locale string) (Copy, bool) { v, ok := localized[locale]; return v, ok }
func ValidLanguage(locale string) bool {
	_, ok := Language(locale)
	return ok || locale == "ko" || locale == "en" || locale == "ja"
}
func Prefix(locale string) string {
	if v, ok := Language(locale); ok {
		return "/" + v.Segment
	}
	if locale == "en" {
		return "/en"
	}
	if locale == "ja" {
		return "/jp"
	}
	return "/kr"
}
func (v Copy) community(flair, kind, name string, total int) (string, string) {
	title, msg := v.Feed, v.Comment
	switch flair {
	case "question":
		title, msg = v.Question, v.Answer
	case "achievement":
		title, msg = v.Achievement, v.AchComment
	}
	switch kind {
	case CommunityLike:
		msg = v.Like
	case CommunityMention:
		msg = v.Mention
	case CommunityReply:
		msg = v.Reply
	}
	if total > 1 && kind != CommunityMention {
		msg += fmt.Sprintf(" (%d)", total)
	}
	return title, name + msg
}
