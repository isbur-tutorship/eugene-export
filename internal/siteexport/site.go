package siteexport

import (
	"fmt"
	"strings"
	"time"
)

// Site is window.SITE in docs/js/site.js.
// The open eugene change (PR #1, branch cursor/site-data-files-5c6b) loads
// catalog.js, then site.js, then app.js. catalog.js itself is unchanged.
type Site struct {
	Heading           string    `json:"heading"`
	Subject           string    `json:"subject"`
	Period            string    `json:"period"`
	Description       string    `json:"description"`
	Lede              string    `json:"lede"`
	SearchPlaceholder string    `json:"searchPlaceholder"`
	Examples          []string  `json:"examples"`
	EmptyNone         string    `json:"emptyNone"`
	EmptyNotes        string    `json:"emptyNotes"`
	Footer            string    `json:"footer"`
	Topics            []string  `json:"topics"`
	Kinds             []KindRef `json:"kinds"`
}

// KindRef is one filter chip. ID matches photo.kind.
type KindRef struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}

const (
	siteHeading    = "Конспект занятий"
	siteSubject    = "Математика"
	siteLede       = "{count} {word} доски, слайдов и условий. У каждого снимка есть расшифровка, и поиск идёт по ней: по словам, числам и формулам, а также по заметкам занятия."
	siteDesc       = "Фотографии занятий по математике с расшифровкой и поиском по тексту на доске."
	siteEmptyNotes = "На снимках этих слов нет. Совпадения есть в заметках выше."
	siteFooter     = "Тексты сняты с фотографий. Если почерк расходится с расшифровкой, смотрите сам снимок. Жёлтые замечания — это пояснение к кадру, а не строка с доски."
)

var monthName = [...]string{
	"", "январь", "февраль", "март", "апрель", "май", "июнь",
	"июль", "август", "сентябрь", "октябрь", "ноябрь", "декабрь",
}

// buildSite lifts topics and kinds out of the catalog and fills the page copy.
// Topics stay in first-seen order. Kinds stay in KindOrder, and only kinds
// that appear on a photo are listed. The model is not called again.
func buildSite(archive Archive) (Site, error) {
	topics := topicOrder(archive.Photos)
	examples := append([]string(nil), topics...)
	if len(examples) > 4 {
		examples = examples[:4]
	}
	if examples == nil {
		examples = []string{}
	}
	site := Site{
		Heading:           siteHeading,
		Subject:           siteSubject,
		Period:            periodLabel(archive.Lessons),
		Description:       siteDesc,
		Lede:              siteLede,
		SearchPlaceholder: searchPlaceholder(examples),
		Examples:          examples,
		EmptyNone:         emptyNone(topics),
		EmptyNotes:        siteEmptyNotes,
		Footer:            siteFooter,
		Topics:            topics,
		Kinds:             kindsUsed(archive.Photos),
	}
	if err := validateSite(site, archive); err != nil {
		return Site{}, err
	}
	return site, nil
}

func kindsUsed(photos []Photo) []KindRef {
	seen := map[string]struct{}{}
	for _, photo := range photos {
		seen[strings.TrimSpace(photo.Kind)] = struct{}{}
	}
	var out []KindRef
	for _, id := range KindOrder {
		if _, ok := seen[id]; !ok {
			continue
		}
		out = append(out, KindRef{ID: id, Label: KindLabel[id]})
	}
	return out
}

func periodLabel(lessons []Lesson) string {
	if len(lessons) == 0 {
		return ""
	}
	first, err1 := time.Parse("2006-01-02", lessons[0].ID)
	last, err2 := time.Parse("2006-01-02", lessons[len(lessons)-1].ID)
	if err1 != nil || err2 != nil {
		return ""
	}
	if last.Before(first) {
		first, last = last, first
	}
	if first.Year() == last.Year() && first.Month() == last.Month() {
		return fmt.Sprintf("%s %d", monthName[first.Month()], first.Year())
	}
	if first.Year() == last.Year() {
		return fmt.Sprintf("%s–%s %d", monthName[first.Month()], monthName[last.Month()], first.Year())
	}
	return fmt.Sprintf("%s %d–%s %d", monthName[first.Month()], first.Year(), monthName[last.Month()], last.Year())
}

func searchPlaceholder(examples []string) string {
	if len(examples) == 0 {
		return "Слово, число или формула"
	}
	return "Например: " + strings.Join(examples, ", ")
}

func emptyNone(topics []string) string {
	switch len(topics) {
	case 0:
		return "Ничего не нашлось."
	case 1:
		return fmt.Sprintf("Ничего не нашлось. Попробуйте «%s».", topics[0])
	case 2:
		return fmt.Sprintf("Ничего не нашлось. Попробуйте «%s» или «%s».", topics[0], topics[1])
	default:
		return fmt.Sprintf("Ничего не нашлось. Попробуйте «%s», «%s» или «%s».", topics[0], topics[1], topics[2])
	}
}

func validateSite(site Site, archive Archive) error {
	if strings.TrimSpace(site.Heading) == "" {
		return fmt.Errorf("site.js: пустое поле heading")
	}
	if strings.TrimSpace(site.Description) == "" {
		return fmt.Errorf("site.js: пустое поле description")
	}
	if strings.TrimSpace(site.Lede) == "" || !strings.Contains(site.Lede, "{count}") || !strings.Contains(site.Lede, "{word}") {
		return fmt.Errorf("site.js: в lede нужны метки {count} и {word}")
	}
	if strings.TrimSpace(site.SearchPlaceholder) == "" {
		return fmt.Errorf("site.js: пустое поле searchPlaceholder")
	}
	if site.Examples == nil {
		return fmt.Errorf("site.js: нет поля examples")
	}
	for _, example := range site.Examples {
		if strings.TrimSpace(example) == "" {
			return fmt.Errorf("site.js: пустой пример поиска")
		}
	}
	if strings.TrimSpace(site.EmptyNone) == "" || strings.TrimSpace(site.EmptyNotes) == "" || strings.TrimSpace(site.Footer) == "" {
		return fmt.Errorf("site.js: пустая подсказка пустого результата или подвал")
	}
	onPhoto := map[string]struct{}{}
	for _, photo := range archive.Photos {
		for _, topic := range cleanList(photo.Topics) {
			onPhoto[topic] = struct{}{}
		}
	}
	listed := map[string]struct{}{}
	for _, topic := range site.Topics {
		topic = strings.TrimSpace(topic)
		if topic == "" {
			return fmt.Errorf("site.js: пустая тема")
		}
		if _, ok := listed[topic]; ok {
			return fmt.Errorf("site.js: повтор темы %q", topic)
		}
		listed[topic] = struct{}{}
		if _, ok := onPhoto[topic]; !ok {
			return fmt.Errorf("site.js: тема %q не встречается на снимках", topic)
		}
	}
	if len(listed) != len(onPhoto) {
		return fmt.Errorf("site.js: topics не совпадают с темами снимков")
	}
	kindSet := map[string]struct{}{}
	var previous string
	order := map[string]int{}
	for i, id := range KindOrder {
		order[id] = i
	}
	for _, kind := range site.Kinds {
		if strings.TrimSpace(kind.ID) == "" || strings.TrimSpace(kind.Label) == "" {
			return fmt.Errorf("site.js: пустой вид")
		}
		if !knownKind(kind.ID) {
			return fmt.Errorf("site.js: неизвестный вид %q", kind.ID)
		}
		if KindLabel[kind.ID] != kind.Label {
			return fmt.Errorf("site.js: подпись вида %s должна быть %s", kind.ID, KindLabel[kind.ID])
		}
		if _, ok := kindSet[kind.ID]; ok {
			return fmt.Errorf("site.js: повтор вида %s", kind.ID)
		}
		if previous != "" && order[kind.ID] < order[previous] {
			return fmt.Errorf("site.js: виды идут не в порядке доска, теория, условие")
		}
		previous = kind.ID
		kindSet[kind.ID] = struct{}{}
	}
	for _, photo := range archive.Photos {
		if _, ok := kindSet[strings.TrimSpace(photo.Kind)]; !ok {
			return fmt.Errorf("site.js: вид %q есть на снимке %s и отсутствует в kinds", photo.Kind, photo.ID)
		}
	}
	return nil
}
