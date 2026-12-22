package imports

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"
)

const (
	EncodingUTF8        = "utf-8"
	EncodingUTF8BOM     = "utf-8-bom"
	EncodingWindows1250 = "windows-1250"
	EncodingISO8859_2   = "iso-8859-2"
	EncodingUTF16LE     = "utf-16le"
	EncodingUTF16BE     = "utf-16be"
)

var windows1250Table = [128]rune{
	'\u20AC', '\u0081', '\u201A', '\u0083', '\u201E', '\u2026', '\u2020', '\u2021',
	'\u0088', '\u2030', '\u0160', '\u2039', '\u015A', '\u0164', '\u017D', '\u0179',
	'\u0090', '\u2018', '\u2019', '\u201C', '\u201D', '\u2022', '\u2013', '\u2014',
	'\u0098', '\u2122', '\u0161', '\u203A', '\u015B', '\u0165', '\u017E', '\u017A',
	'\u00A0', '\u02C7', '\u02D8', '\u0141', '\u00A4', '\u0104', '\u00A6', '\u00A7',
	'\u00A8', '\u00A9', '\u015E', '\u00AB', '\u00AC', '\u00AD', '\u00AE', '\u017B',
	'\u00B0', '\u00B1', '\u02DB', '\u0142', '\u00B4', '\u00B5', '\u00B6', '\u00B7',
	'\u00B8', '\u0105', '\u015F', '\u00BB', '\u013D', '\u02DD', '\u013E', '\u017C',
	'\u0154', '\u00C1', '\u00C2', '\u0102', '\u00C4', '\u0139', '\u0106', '\u00C7',
	'\u010C', '\u00C9', '\u0118', '\u00CB', '\u011A', '\u00CD', '\u00CE', '\u010E',
	'\u0110', '\u0143', '\u0147', '\u00D3', '\u00D4', '\u0150', '\u00D6', '\u00D7',
	'\u0158', '\u016E', '\u00DA', '\u0170', '\u00DC', '\u00DD', '\u0162', '\u00DF',
	'\u0155', '\u00E1', '\u00E2', '\u0103', '\u00E4', '\u013A', '\u0107', '\u00E7',
	'\u010D', '\u00E9', '\u0119', '\u00EB', '\u011B', '\u00ED', '\u00EE', '\u010F',
	'\u0111', '\u0144', '\u0148', '\u00F3', '\u00F4', '\u0151', '\u00F6', '\u00F7',
	'\u0159', '\u016F', '\u00FA', '\u0171', '\u00FC', '\u00FD', '\u0163', '\u02D9',
}

var iso88592Table = [128]rune{
	'\u0080', '\u0081', '\u0082', '\u0083', '\u0084', '\u0085', '\u0086', '\u0087',
	'\u0088', '\u0089', '\u008A', '\u008B', '\u008C', '\u008D', '\u008E', '\u008F',
	'\u0090', '\u0091', '\u0092', '\u0093', '\u0094', '\u0095', '\u0096', '\u0097',
	'\u0098', '\u0099', '\u009A', '\u009B', '\u009C', '\u009D', '\u009E', '\u009F',
	'\u00A0', '\u0104', '\u02D8', '\u0141', '\u00A4', '\u013D', '\u015A', '\u00A7',
	'\u00A8', '\u0160', '\u015E', '\u0164', '\u0179', '\u00AD', '\u017D', '\u017B',
	'\u00B0', '\u0105', '\u02DB', '\u0142', '\u00B4', '\u013E', '\u015B', '\u02C7',
	'\u00B8', '\u0161', '\u015F', '\u0165', '\u017A', '\u02DD', '\u017E', '\u017C',
	'\u0154', '\u00C1', '\u00C2', '\u0102', '\u00C4', '\u0139', '\u0106', '\u00C7',
	'\u010C', '\u00C9', '\u0118', '\u00CB', '\u011A', '\u00CD', '\u00CE', '\u010E',
	'\u0110', '\u0143', '\u0147', '\u00D3', '\u00D4', '\u0150', '\u00D6', '\u00D7',
	'\u0158', '\u016E', '\u00DA', '\u0170', '\u00DC', '\u00DD', '\u0162', '\u00DF',
	'\u0155', '\u00E1', '\u00E2', '\u0103', '\u00E4', '\u013A', '\u0107', '\u00E7',
	'\u010D', '\u00E9', '\u0119', '\u00EB', '\u011B', '\u00ED', '\u00EE', '\u010F',
	'\u0111', '\u0144', '\u0148', '\u00F3', '\u00F4', '\u0151', '\u00F6', '\u00F7',
	'\u0159', '\u016F', '\u00FA', '\u0171', '\u00FC', '\u00FD', '\u0163', '\u02D9',
}

var windows1250PolishBytes = []byte{0x8C, 0x8F, 0x9C, 0x9F, 0xA5, 0xB9}
var iso88592PolishBytes = []byte{0xA1, 0xA6, 0xAC, 0xB1, 0xB6, 0xBC}

func normalizeLineEndings(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	return strings.ReplaceAll(s, "\r", "\n")
}

func decodeSingleByte(content []byte, table *[128]rune) string {
	var b strings.Builder
	b.Grow(len(content))
	for _, c := range content {
		if c < 0x80 {
			b.WriteByte(c)
		} else {
			b.WriteRune(table[int(c)-0x80])
		}
	}
	return b.String()
}

func polishEncodingScore(content []byte, markers []byte) int {
	score := 0
	for _, b := range content {
		for _, m := range markers {
			if b == m {
				score++
				break
			}
		}
	}
	return score
}

func decodedTextScore(s string) int {
	score := 0
	for _, r := range s {
		switch {
		case unicode.IsControl(r):
			score -= 4
		case unicode.IsSymbol(r):
			score -= 3
		case unicode.IsLetter(r):
			score += 2
			switch r {
			case 'ą', 'ć', 'ę', 'ł', 'ń', 'ó', 'ś', 'ź', 'ż', 'Ą', 'Ć', 'Ę', 'Ł', 'Ń', 'Ó', 'Ś', 'Ź', 'Ż':
				score += 2
			}
		}
	}
	return score
}

func decodeUTF16(content []byte, bigEndian bool) (string, error) {
	if len(content)%2 != 0 {
		return "", fmt.Errorf("invalid UTF-16 byte length")
	}
	units := make([]uint16, 0, len(content)/2)
	for i := 0; i < len(content); i += 2 {
		if bigEndian {
			units = append(units, uint16(content[i])<<8|uint16(content[i+1]))
		} else {
			units = append(units, uint16(content[i+1])<<8|uint16(content[i]))
		}
	}
	text := string(utf16.Decode(units))
	if strings.ContainsRune(text, utf8.RuneError) {
		return "", fmt.Errorf("invalid UTF-16 text")
	}
	return text, nil
}

func DecodeTextBytes(content []byte) (string, string, error) {
	if len(content) == 0 {
		return "", "", fmt.Errorf("text input is empty")
	}
	var text, enc string
	switch {
	case len(content) >= 3 && content[0] == 0xEF && content[1] == 0xBB && content[2] == 0xBF:
		body := content[3:]
		if !utf8.Valid(body) {
			return "", "", fmt.Errorf("invalid UTF-8 text after BOM")
		}
		text = string(body)
		enc = EncodingUTF8BOM
	case len(content) >= 2 && content[0] == 0xFF && content[1] == 0xFE:
		decoded, err := decodeUTF16(content[2:], false)
		if err != nil {
			return "", "", err
		}
		text = decoded
		enc = EncodingUTF16LE
	case len(content) >= 2 && content[0] == 0xFE && content[1] == 0xFF:
		decoded, err := decodeUTF16(content[2:], true)
		if err != nil {
			return "", "", err
		}
		text = decoded
		enc = EncodingUTF16BE
	case utf8.Valid(content):
		text = string(content)
		enc = EncodingUTF8
	default:
		winText := decodeSingleByte(content, &windows1250Table)
		isoText := decodeSingleByte(content, &iso88592Table)
		winScore := polishEncodingScore(content, windows1250PolishBytes)
		isoScore := polishEncodingScore(content, iso88592PolishBytes)
		winTextScore := decodedTextScore(winText)
		isoTextScore := decodedTextScore(isoText)
		chooseISO := isoTextScore > winTextScore
		if isoTextScore == winTextScore {
			if isoScore != winScore {
				chooseISO = isoScore > winScore
			} else {
				chooseISO = false
			}
		}
		if chooseISO {
			text = isoText
			enc = EncodingISO8859_2
		} else {
			text = winText
			enc = EncodingWindows1250
		}
	}
	if strings.TrimSpace(text) == "" {
		return "", "", fmt.Errorf("text input is empty")
	}
	return normalizeLineEndings(text), enc, nil
}
