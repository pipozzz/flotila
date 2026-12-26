package rdap

import (
	"net/netip"
	"strings"
)

// Registrable domains without the whole public suffix list: a name is
// registered one label below its public suffix. The suffix is the last
// label, or the last two when they are a known second-level suffix
// (co.uk, com.au, ...). Lookup callers that get ErrNotFound for a name
// with more labels may try Longer (a suffix this list lacks).

// secondLevel are common public suffixes of two labels at ccTLD
// registries (ICANN section of the public suffix list).
var secondLevel = map[string]bool{}

func init() {
	for _, s := range strings.Fields(`
		ac.uk co.uk gov.uk ltd.uk me.uk net.uk nhs.uk org.uk plc.uk police.uk sch.uk
		asn.au com.au edu.au gov.au id.au net.au org.au
		ac.nz co.nz geek.nz gen.nz govt.nz iwi.nz kiwi.nz maori.nz net.nz org.nz school.nz
		ac.jp co.jp ed.jp go.jp gr.jp lg.jp ne.jp or.jp
		ac.kr co.kr go.kr ne.kr or.kr re.kr
		com.br net.br org.br gov.br edu.br art.br blog.br eco.br emp.br eng.br ind.br inf.br log.br
		com.cn net.cn org.cn gov.cn edu.cn ac.cn
		com.hk net.hk org.hk edu.hk gov.hk idv.hk
		com.tw net.tw org.tw edu.tw gov.tw idv.tw
		com.sg net.sg org.sg edu.sg gov.sg per.sg
		com.my net.my org.my edu.my gov.my
		co.in net.in org.in firm.in gen.in ind.in ac.in edu.in gov.in res.in
		co.id or.id web.id ac.id go.id my.id net.id
		co.th in.th ac.th go.th or.th net.th
		com.ph net.ph org.ph
		com.vn net.vn org.vn edu.vn gov.vn
		co.za net.za org.za web.za gov.za ac.za
		co.ke or.ke ne.ke ac.ke go.ke
		com.ng org.ng net.ng edu.ng gov.ng
		com.eg net.eg org.eg edu.eg gov.eg
		co.il org.il net.il ac.il gov.il muni.il
		com.tr net.tr org.tr gen.tr biz.tr info.tr web.tr edu.tr gov.tr
		com.mx net.mx org.mx edu.mx gob.mx
		com.ar net.ar org.ar edu.ar gob.ar int.ar
		com.co net.co org.co nom.co edu.co gov.co
		com.pe net.pe org.pe nom.pe edu.pe gob.pe
		co.ve com.ve net.ve org.ve web.ve
		com.uy net.uy org.uy edu.uy gub.uy
		cl gob.cl
		com.ua net.ua org.ua in.ua kiev.ua gov.ua edu.ua
		com.ru net.ru org.ru msk.ru spb.ru
		com.pl net.pl org.pl info.pl biz.pl waw.pl edu.pl gov.pl
		co.at or.at ac.at gv.at
		com.es nom.es org.es gob.es edu.es
		com.pt org.pt edu.pt gov.pt
		com.gr net.gr org.gr edu.gr gov.gr
		com.cy net.cy org.cy
		com.mt net.mt org.mt edu.mt
		co.hu org.hu info.hu
		co.no
		com.sa net.sa org.sa edu.sa gov.sa
		co.ae net.ae org.ae ac.ae gov.ae
		com.pk net.pk org.pk edu.pk gov.pk
		com.bd net.bd org.bd
		com.lk org.lk edu.lk
		com.np org.np
		co.tz or.tz ac.tz
		co.ug or.ug ac.ug
		co.zw org.zw
		com.gh org.gh edu.gh
		co.ma net.ma org.ma
		com.tn
		eu.org
	`) {
		if strings.Contains(s, ".") {
			secondLevel[s] = true
		}
	}
}

// Registrable is the name registered at a registry for host: one label
// below its public suffix ("" for an IP address, a single label, a
// public suffix itself or a local name).
func Registrable(host string) string {
	host = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	host = strings.TrimPrefix(host, "*.")
	if !validName(host) {
		return ""
	}
	labels := strings.Split(host, ".")
	if len(labels) < 2 || localTLD[labels[len(labels)-1]] {
		return ""
	}
	n := 2
	if len(labels) >= 2 && secondLevel[strings.Join(labels[len(labels)-2:], ".")] {
		n = 3
	}
	if len(labels) < n {
		return ""
	}
	return strings.Join(labels[len(labels)-n:], ".")
}

// Longer is the name one label longer than reg that host is under ("" when
// host is reg): for a registry that answers 404 for reg because its suffix
// has more labels than Registrable knows.
func Longer(host, reg string) string {
	host = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	host = strings.TrimPrefix(host, "*.")
	if !strings.HasSuffix(host, "."+reg) {
		return ""
	}
	rest := strings.Split(strings.TrimSuffix(host, "."+reg), ".")
	return rest[len(rest)-1] + "." + reg
}

// localTLD: names that are never registered.
var localTLD = map[string]bool{"localhost": true, "local": true, "internal": true, "test": true, "example": true,
	"invalid": true, "lan": true, "home": true, "corp": true, "localdomain": true, "arpa": true, "onion": true, "alt": true}

// validName: letters, digits, hyphens (and xn-- punycode) in labels of
// 1-63, at most 253 in all, not an IP address.
func validName(s string) bool {
	if s == "" || len(s) > 253 {
		return false
	}
	if _, err := netip.ParseAddr(s); err == nil {
		return false
	}
	for _, l := range strings.Split(s, ".") {
		if l == "" || len(l) > 63 || l[0] == '-' || l[len(l)-1] == '-' {
			return false
		}
		for _, c := range l {
			if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
				return false
			}
		}
	}
	return true
}
