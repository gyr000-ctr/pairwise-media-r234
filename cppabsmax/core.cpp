#include "core.hpp"

namespace core {

namespace {

// 单条记录允许的最大元素数（与其它语言版本一致）。
constexpr std::size_t kMaxCount = 256;

// 每条元素的字节数（uint32，小端）。
constexpr std::size_t kElemBytes = 4;

// 版本号 -> 计数字段宽度；未知版本返回 0。
constexpr std::size_t count_width(std::uint8_t ver) {
  switch (ver) {
    case 1:
      return 1;
    case 2:
      return 2;
    case 3:
      return 4;
    default:
      return 0;
  }
}

// 各错误编号。
constexpr int kErrTooLong = 1;
constexpr int kErrChecksum = 2;
constexpr int kErrVersion = 3;
constexpr int kErrTrunc = 4;

// 上次 parse 的错误序列（每次 parse 开头清空，不跨调用累积）。
std::vector<int>& error_slot() {
  static thread_local std::vector<int> slot;
  return slot;
}

}  // namespace

std::vector<double> parse(const std::uint8_t* data, std::size_t n) {
  std::vector<double> out;
  error_slot().clear();
  if (data == nullptr) n = 0;

  std::size_t i = 0;
  while (i < n) {
    const std::uint8_t ver = data[i];
    const std::size_t w = count_width(ver);
    if (w == 0) {
      // 未知版本：丢弃该字节，从下一条记录继续。
      error_slot().push_back(kErrVersion);
      ++i;
      continue;
    }
    // 头部 = 版本号 + 计数（大端）。
    if (n - i < 1 + w) {
      error_slot().push_back(kErrTrunc);
      break;
    }
    std::uint32_t count = 0;
    for (std::size_t k = 1; k <= w; ++k)
      count = (count << 8) | static_cast<std::uint32_t>(data[i + k]);
    const std::size_t body_begin = i + 1 + w;
    const std::size_t body_len = static_cast<std::size_t>(count) * kElemBytes;
    const std::size_t trailer = ver == 3 ? 1 : 0;
    const std::size_t rec_end = body_begin + body_len + trailer;
    if (count > kMaxCount) {
      // 长度越界：按声明长度整条跳过，让后续记录仍能对齐解析。
      error_slot().push_back(kErrTooLong);
      i = rec_end;
      continue;
    }
    if (n - body_begin < body_len + trailer) {
      error_slot().push_back(kErrTrunc);
      break;
    }
    // 先对整条记录做校验（版本 3），不符则整条丢弃，不产出统计值。
    if (trailer != 0) {
      std::uint8_t sum = 0;
      for (std::size_t k = body_begin; k < body_begin + body_len; ++k)
        sum = static_cast<std::uint8_t>(sum + data[k]);
      if (data[body_begin + body_len] != sum) {
        // 校验不符：整条记录跳过，后续记录照常解析。
        error_slot().push_back(kErrChecksum);
        i = rec_end;
        continue;
      }
    }

    // 统计值：元素的绝对值最大值。元素按小端存放，视为有符号 int32。
    double max_abs = 0.0;
    for (std::size_t e = 0; e < count; ++e) {
      const std::size_t off = body_begin + e * kElemBytes;
      const std::uint32_t raw =
          static_cast<std::uint32_t>(data[off]) |
          (static_cast<std::uint32_t>(data[off + 1]) << 8) |
          (static_cast<std::uint32_t>(data[off + 2]) << 16) |
          (static_cast<std::uint32_t>(data[off + 3]) << 24);
      // 先转成有符号值，再取绝对值；INT32_MIN 用宽类型求值，避免溢出。
      const std::int32_t v = static_cast<std::int32_t>(raw);
      const double abs_v =
          v == INT32_MIN ? 2147483648.0 : static_cast<double>(v < 0 ? -v : v);
      if (abs_v > max_abs) max_abs = abs_v;
    }
    out.push_back(max_abs);
    i = rec_end;
  }
  return out;
}

const std::vector<int>& errors() { return error_slot(); }

}  // namespace core
