package gsum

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

// errTrunc 是 Close 时流末尾仍停在未完成记录上所返回的错误。
var errTrunc = &truncError{}

type truncError struct{}

func (*truncError) Error() string { return "gsum: truncated record" }

// 解析阶段。状态只描述“当前记录还差什么字节”，与 Feed 的切分位置无关，
// 因此任意切法（包括逐字节）得到的结果和错误序列都与整条重算一致。
const (
	stSync  uint8 = iota // 等待一条新记录的版本字节
	stCount              // 收齐大端计数域（宽度由版本决定）
	stBody               // 接收 count 个小端 uint32 元素
	stCheck              // 接收版本 3 的载荷校验字节
	stSkip               // 丢弃一条超长记录按帧声明的剩余字节
)

// Parser 逐字节增量解析记录流。
//
// 解析器只保存当前记录的标量进度，不缓存输入分片，也不按记录数分配
// 缓冲，所以常驻内存为常数级（远小于 4 KB），且不会随流长度增长。
type Parser struct {
	errs []ErrCode

	state uint8

	ver byte // 当前记录版本
	w   int  // 计数域宽度：v1=1，v2=2，v3=4

	cnt  uint64 // 计数域解码出的元素数
	pos  int    // 计数域已读字节数
	need int    // 元素体总字节数 = int(cnt)*4（仅 cnt<=MaxCount 时建立）

	bodyN  int    // 元素体已读字节数
	cur    uint32 // 正在拼装的小端元素
	curPos int    // 当前元素已填字节位置 0..3
	sum    uint64 // 已收齐元素的精确整数和（最大 256*(2^32-1) < 2^53）

	csum byte // 版本 3 元素体字节累加和（byte 加法自然模 256）

	skip uint64 // 超长记录尚需丢弃的字节数（含 v3 校验字节）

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
	return &Parser{state: stSync}
}

// Feed 喂入一段字节，返回本次收齐的每条记录的元素和（每条记录一个
// float64，按记录顺序）。跨 Feed 的半条记录由 Parser 内部状态接续；
// 畸形记录按错误编号表记入 Errors 并跳过其帧范围，后续记录继续解析。
func (p *Parser) Feed(chunk []byte) ([]float64, error) {
	if p.closed {
		return nil, nil
	}

	var out []float64

	for i := 0; i < len(chunk); {
		// 超长记录：按头部声明的帧长整体丢弃。丢弃过程不逐字节驱动状态，
		// 也不缓存载荷，避免长度字段越界（如 v3 计数达 2^32-1）时
		// 分配巨型缓冲或发生越界。
		if p.state == stSkip {
			avail := uint64(len(chunk) - i)
			if avail <= p.skip {
				p.skip -= avail
				i = len(chunk)
			} else {
				i += int(p.skip)
				p.skip = 0
				p.state = stSync
			}
			continue
		}

		b := chunk[i]
		i++

		switch p.state {
		case stSync:
			w, ok := width(b)
			if !ok {
				// 未知版本无法确定计数域宽度与帧长，唯一可确定的边界是
				// 版本字节本身：拒绝该字节，下一字节即按新记录重新同步。
				p.errs = append(p.errs, ErrVersion)
				continue
			}
			p.ver = b
			p.w = w
			p.cnt = 0
			p.pos = 0
			p.state = stCount

		case stCount:
			p.cnt = p.cnt<<8 | uint64(b)
			p.pos++
			if p.pos < p.w {
				continue
			}

			// 计数域收齐，先做长度上限判定。
			if p.cnt > MaxCount {
				p.errs = append(p.errs, ErrTooLong)
				p.skip = p.cnt * 4
				if p.ver == 3 {
					p.skip++ // v3 帧尾还有一个校验字节
				}
				p.state = stSkip
				continue
			}

			p.need = int(p.cnt) * 4
			p.bodyN = 0
			p.cur = 0
			p.curPos = 0
			p.sum = 0
			p.csum = 0

			if p.need == 0 {
				// 空载荷：v3 仍带一个值为 0 的校验字节；其余版本立即产出 0。
				if p.ver == 3 {
					p.state = stCheck
				} else {
					out = append(out, 0)
					p.state = stSync
				}
				continue
			}
			p.state = stBody

		case stBody:
			if p.ver == 3 {
				p.csum += b
			}
			p.cur |= uint32(b) << (8 * p.curPos)
			p.curPos++
			p.bodyN++

			if p.curPos == 4 {
				p.sum += uint64(p.cur)
				p.cur = 0
				p.curPos = 0
			}

			if p.bodyN == p.need {
				if p.ver == 3 {
					p.state = stCheck
				} else {
					out = append(out, float64(p.sum))
					p.state = stSync
				}
			}

		case stCheck:
			if p.csum == b {
				out = append(out, float64(p.sum))
			} else {
				p.errs = append(p.errs, ErrChecksum)
			}
			p.state = stSync
		}
	}

	return out, nil
}

// Close 结束解析。若流在一条尚未收齐的正常记录中途结束，追加 ErrTrunc
// 并返回该错误；已判定 ErrTooLong 的记录按声明长度跳过，流在此处结束
// 时不重复上报截断。重复调用 Close 幂等。
func (p *Parser) Close() error {
	if p.closed {
		return nil
	}
	p.closed = true

	if p.state != stSync && p.state != stSkip {
		p.errs = append(p.errs, ErrTrunc)
		return errTrunc
	}
	return nil
}

// Errors 返回按出现顺序排列的错误编号序列。
func (p *Parser) Errors() []ErrCode {
	return p.errs
}
