package gpop

import "math/bits"

// MaxCount 是单条记录允许的最大元素数。
const MaxCount = 256

// ErrCode 是错误编号。
type ErrCode int

// 错误编号表。
const (
	ErrTooLong  ErrCode = 1
	ErrChecksum ErrCode = 2
	ErrVersion  ErrCode = 3
	ErrTrunc    ErrCode = 4
)

// 解析器状态。解析按字段划分，跨 Feed 保留字段内进度，
// 因此任意切法都等价于整条重算。
const (
	stVersion = iota // 等待记录头版本字节
	stCount          // 正在读计数域
	stBody           // 正在读元素体
	stCheck          // 正在读版本 3 的校验字节
)

// Parser 逐字节增量解析记录流。
type Parser struct {
	errs []ErrCode

	st     int
	ver    byte
	w      int    // 计数域字节宽度
	nread  int    // 计数域已读字节数
	count  uint32 // 计数值
	left   int    // 元素体剩余字节数
	pop    uint32 // 当前记录已读元素的置位总数
	csp    byte   // 元素体字节和（用于校验）
	closed bool
}

func width(ver byte) (int, bool) {
	switch ver {
	case 1:
		return 1, true
	case 2:
		return 2, true
	case 3:
		return 4, true
	}
	return 0, false
}

// New 构造解析器。
func New() *Parser {
	return &Parser{st: stVersion}
}

// Feed 喂入一段字节，返回本次解出的结果。
//
// 结果在每个记录收齐后按记录顺序追加，值为该记录所有元素中置位
// （值为 1 的二进制位）的总数。跨 Feed 的部分记录保存在解析器状态
// 中，因此切分位置不影响结果。
func (p *Parser) Feed(chunk []byte) ([]float64, error) {
	if p.closed {
		return nil, nil
	}
	var out []float64
	for i := 0; i < len(chunk); i++ {
		b := chunk[i]
		switch p.st {
		case stVersion:
			w, ok := width(b)
			if !ok {
				// 版本字节非法，仅丢弃该字节，后续字节从记录头重新解析。
				p.errs = append(p.errs, ErrVersion)
				continue
			}
			p.ver = b
			p.w = w
			p.nread = 0
			p.count = 0
			p.st = stCount

		case stCount:
			p.count = p.count<<8 | uint32(b)
			p.nread++
			if p.nread < p.w {
				continue
			}
			if p.count > MaxCount {
				// 长度越界：丢弃整个记录头（版本 + 计数域），不读取元素体。
				p.errs = append(p.errs, ErrTooLong)
				p.st = stVersion
				continue
			}
			p.pop = 0
			p.csp = 0
			p.left = int(p.count) * 4
			switch {
			case p.ver == 3:
				p.st = stCheck
				if p.left != 0 {
					p.st = stBody
				}
			case p.left == 0:
				out = append(out, 0)
				p.st = stVersion
			default:
				p.st = stBody
			}

		case stBody:
			p.pop += uint32(bits.OnesCount8(b))
			p.csp += b
			p.left--
			if p.left == 0 {
				if p.ver == 3 {
					p.st = stCheck
				} else {
					out = append(out, float64(p.pop))
					p.st = stVersion
				}
			}

		case stCheck:
			if b == p.csp {
				out = append(out, float64(p.pop))
			} else {
				p.errs = append(p.errs, ErrChecksum)
			}
			p.st = stVersion
		}
	}
	return out, nil
}

// Close 结束解析并给出截断错误。
func (p *Parser) Close() error {
	if p.closed {
		return nil
	}
	p.closed = true
	if p.st != stVersion {
		p.errs = append(p.errs, ErrTrunc)
		p.st = stVersion
	}
	return nil
}

// Errors 返回错误编号序列。
func (p *Parser) Errors() []ErrCode {
	return p.errs
}
