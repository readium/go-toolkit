package extensions

// MaxHostLength is the most bytes the host name of a URL, without its port,
// may take for the toolkit to put it through IDNA (golang.org/x/net/idna), as
// URL normalization and net/http do. It is four times 255, the octets of the
// longest DNS name (RFC 1035, section 2.3.4): UTF-8 takes at most four bytes
// for a character that Punycode writes in at least one, so a longer host
// can't be a DNS name. IDNA takes time in the square of the length of a label,
// seconds for a host of some ten thousand characters.
const MaxHostLength = 4 * 255

// MaxLabelLength is the most characters a label of a host name (the text
// between two dots) may have for URL normalization to put the host through
// IDNA. It is 63, the octets of the longest DNS label (RFC 1035, section
// 2.3.4): Punycode writes each character of a label in at least one, so a
// label of more characters can't be a DNS label.
const MaxLabelLength = 63
