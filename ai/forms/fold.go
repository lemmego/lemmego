package forms

import (
	"strings"
	"unicode"
)

// foldCompatibility reads fullwidth forms as ASCII and drops combining
// marks, so fullwidth "ｐａｓｓｗｏｒｄ" and "password" with combining accents read as "password". A small
// table rather than Unicode normalisation, which would add a dependency for
// the handful of forms a deny-list needs.
func foldCompatibility(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r >= 0xff01 && r <= 0xff5e:
			return r - 0xfee0
		case r >= 0x0300 && r <= 0x036f, r >= 0x1ab0 && r <= 0x1aff, r >= 0x20d0 && r <= 0x20ff:
			return -1
		case r == 0x200b || r == 0x200c || r == 0x200d || r == 0x2060 || r == 0x00ad:
			// Zero-width characters and the soft hyphen, which split a word
			// without showing.
			return -1
		}
		return r
	}, s)
}

func toLower(r rune) rune {
	r = unicode.ToLower(r)
	if base, ok := accents[r]; ok {
		return base
	}
	return r
}

func isLetterOrDigit(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }

// accents maps accented Latin letters to their base letter.
var accents = func() map[rune]rune {
	table := map[rune]string{
		'a': "àáâãäåāăą", 'c': "çćĉċč", 'd': "ďđ", 'e': "èéêëēĕėęě", 'g': "ĝğġģ", 'h': "ĥħ",
		'i': "ìíîïĩīĭįı", 'j': "ĵ", 'k': "ķ", 'l': "ĺļľŀł", 'n': "ñńņňŉ", 'o': "òóôõöøōŏő",
		'r': "ŕŗř", 's': "śŝşšș", 't': "ţťŧț", 'u': "ùúûüũūŭůűų", 'w': "ŵ", 'y': "ýÿŷ", 'z': "źżž",
	}
	m := map[rune]rune{}
	for base, letters := range table {
		for _, r := range letters {
			m[r] = base
		}
	}
	return m
}()

// lookalikes maps letters from other scripts that look like Latin ones, so
// "раsswоrd" written with Cyrillic р, а and о is read as "password".
var lookalikes = func() map[rune]rune {
	pairs := "аaеeоoрpсcуyхxіiјjѕsԁdһhӏlԛqԝwАaВbЕeКkМmНhОoРpСcТtХxΑaΒbΕeΗhΙiΚkΜmΝnΟoΡpΤtΥyΧxαaοoρpνvτtκkιiυu"
	m := map[rune]rune{}
	runes := []rune(pairs)
	for i := 0; i+1 < len(runes); i += 2 {
		m[runes[i]] = runes[i+1]
	}
	return m
}()
