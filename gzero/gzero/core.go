package gzero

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

// 解析器状态。记录布局为：版本字节、元素数字段（宽度由版本决定，大端）、
// 每元素 4 字节（小端），版本 3 末尾再跟一个校验字节。
const (
	stVersion = iota // 等待版本字节
	stCount          // 读取元素数字段
	stBody           // 读取元素体
	stCheck          // 读取版本 3 的校验字节
)

// retainCap 限制两次 Feed 之间保留的结果缓冲容量（128 × 8 字节 = 1 KB），
// 超出的缓冲不再保留，免得一次大分片把常驻内存抬高到极限之上。
const retainCap = 128

// Parser 逐字节增量解析记录流。
//
// 解析状态只与“已消费的字节”有关，与 Feed 的切法无关：任意切法得到的
// 结果序列和错误编号序列都与整条一次解析相同。解析器不缓存整条记录，
// 也不缓存输入字节，常驻内存与记录长度和分片大小无关。
type Parser struct {
	state   int
	started bool // 已接受版本字节，记录尚未完成
	ver     byte

	width  int    // 元素数字段宽度
	cnt    uint32 // 累计中的元素数
	hdrIdx int    // 元素数字段已读字节数

	bodyRem int    // 元素体剩余字节数
	cur     uint32 // 当前元素的累计值
	curIdx  int    // 当前元素已读字节数
	zeros   int    // 当前记录内零值个数
	sum     byte   // 当前记录元素体字节和（版本 3 校验）

	results []float64 // 本次 Feed 产出的结果，跨调用复用
	errs    []ErrCode // 累计错误编号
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
	return &Parser{}
}

// Feed 喂入一段字节，返回本次解出的结果。
//
// 返回的切片由解析器复用，调用方应在下一次 Feed 前取走其中的值。
// 坏记录只记入错误编号序列；解析从下一个字节继续，不会中止或 panic。
func (p *Parser) Feed(chunk []byte) ([]float64, error) {
	p.results = p.results[:0]
	for _, b := range chunk {
		switch p.state {
		case stVersion:
			w, ok := width(b)
			if !ok {
				p.addErr(ErrVersion)
				p.started = false
				continue
			}
			p.ver = b
			p.started = true
			p.width = w
			p.cnt = 0
			p.hdrIdx = 0
			p.state = stCount

		case stCount:
			p.cnt = p.cnt<<8 | uint32(b)
			p.hdrIdx++
			if p.hdrIdx < p.width {
				continue
			}
			if p.cnt > MaxCount {
				// 长度字段不可信：整条拒绝，从下一个字节重新同步。
				p.addErr(ErrTooLong)
				p.started = false
				p.state = stVersion
				continue
			}
			p.bodyRem = int(p.cnt) * 4
			p.cur = 0
			p.curIdx = 0
			p.zeros = 0
			p.sum = 0
			if p.bodyRem == 0 {
				if p.ver == 3 {
					p.state = stCheck
				} else {
					p.finish()
				}
				continue
			}
			p.state = stBody

		case stBody:
			p.sum += b
			p.cur |= uint32(b) << (8 * uint(p.curIdx))
			p.curIdx++
			p.bodyRem--
			if p.curIdx == 4 {
				// 只有集齐 4 个字节才判定一个元素，跨分片的零值不会被重复计数。
				if p.cur == 0 {
					p.zeros++
				}
				p.cur = 0
				p.curIdx = 0
			}
			if p.bodyRem == 0 {
				if p.ver == 3 {
					p.state = stCheck
				} else {
					p.finish()
				}
			}

		case stCheck:
			if b != p.sum {
				p.addErr(ErrChecksum)
				p.started = false
				p.state = stVersion
				continue
			}
			p.finish()
		}
	}
	res := p.results
	if cap(res) > retainCap {
		p.results = nil
	}
	return res, nil
}

// finish 结束一条合法记录，产出该记录的零值个数。
func (p *Parser) finish() {
	p.results = append(p.results, float64(p.zeros))
	p.started = false
	p.state = stVersion
}

func (p *Parser) addErr(e ErrCode) {
	p.errs = append(p.errs, e)
}

// Close 结束解析并给出截断错误。
//
// 流若停在记录中间，只记一次 ErrTrunc；之后不产生任何结果。
func (p *Parser) Close() error {
	if p.started {
		p.addErr(ErrTrunc)
		p.started = false
		p.state = stVersion
	}
	return nil
}

// Errors 返回错误编号序列。
func (p *Parser) Errors() []ErrCode {
	return p.errs
}
