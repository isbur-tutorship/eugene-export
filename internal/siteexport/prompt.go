package siteexport

import (
	"fmt"
	"strings"
)

func photoPrompt(shot shot) string {
	desc := shot.description
	if desc == "" {
		desc = "(нет)"
	}
	caption := shot.caption
	if caption == "" {
		caption = "(нет)"
	}
	return fmt.Sprintf(`Собери карточку снимка для статического конспекта занятий.
Верни только один JSON-объект, без markdown и без пояснений.
Обязательные поля, все непустые:
- kind: ровно "доска", "теория" или "условие"
- topics: массив коротких тем строчными буквами, хотя бы одна
- title: короткий заголовок
- summary: одно или два предложения
- board: массив строк расшифровки по порядку, хотя бы одна
- keywords: ключевые слова через пробел
Необязательные поля, можно оставить пустыми:
- formulas: массив коротких формул обычным текстом. Не используй LaTeX. Если формулы неясны или их нет, верни пустой массив или не добавляй поле
- caption: короткая подпись или ""
- series: название серии соседних кадров или ""
- remark: замечание к расшифровке, если на снимке ошибка или неоднозначность, иначе ""
Сохранённое описание ниже — исходные данные, но его недостаточно: заполни поля карточки по снимку.
Дата: %s
Время: %s
Имя файла: %s
Подпись сообщения: %s
Сохранённое описание: %s
Тексты этого дня:
%s
`, shot.lessonID, shot.timeHM, shot.fileName, caption, desc, shot.dayText)
}

func lessonPrompt(id string, photos []Photo, dayText string) string {
	var b strings.Builder
	for _, photo := range photos {
		if photo.Lesson != id {
			continue
		}
		fmt.Fprintf(&b, "- %s %s: %s. %s\n", photo.Time, photo.Kind, photo.Title, photo.Summary)
	}
	if b.Len() == 0 {
		b.WriteString("(нет снимков)\n")
	}
	return fmt.Sprintf(`Собери карточку занятия для статического конспекта.
Верни только один JSON-объект, без markdown и без пояснений.
- title: короткий заголовок занятия, непустой
- notes: непустой массив объектов {"tag","text","href"}
  tag — одно из: Итог, Тема, ДЗ, Анонс, Заметка, Ссылка, Теория
  text — непустая строка
  href — только для тега Ссылка, адрес http или https; иначе не добавляй href
Опирайся на тексты переписки и на уже собранные карточки снимков. Не оставляй title и notes пустыми.
Дата: %s
Снимки:
%s
Тексты этого дня:
%s
`, id, b.String(), dayText)
}
