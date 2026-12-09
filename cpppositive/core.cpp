#include "core.hpp"

namespace core {
namespace {

// 单条记录允许的最大元素数（与同题 Go 版本的 MaxCount 一致）。
constexpr std::uint32_t kMaxCount = 256;

// 错误编号：1 长度越界、2 校验不符、3 版本不支持、4 记录截断。
constexpr int kErrTooLong = 1;
constexpr int kErrChecksum = 2;
constexpr int kErrVersion = 3;
constexpr int kErrTrunc = 4;

// 上次 parse 产生的错误编号；parse 每次开始时清空。
std::vector<int> g_errors;

// 大端读计数字段。
std::uint32_t readCount(const std::uint8_t* p, std::size_t w) {
  std::uint32_t v = 0;
  for (std::size_t i = 0; i < w; ++i) v = (v << 8) | p[i];
  return v;
}

// 一条记录（含头与 v3 校验字节）占用的字节数。
std::uint64_t recordBytes(std::size_t w, std::uint32_t count, bool checksum) {
  return std::uint64_t(1 + w) + std::uint64_t(count) * 4 + (checksum ? 1 : 0);
}

}  // namespace

std::vector<double> parse(const std::uint8_t* data, std::size_t n) {
  g_errors.clear();
  std::vector<double> out;

  // 逐条顺序扫描，不缓存输入，也不跨记录保存状态：
  // 任意切法的前缀结果与整条重算天然一致。
  std::size_t pos = 0;
  while (pos < n) {
    const std::uint8_t ver = data[pos];
    std::size_t w = 0;
    switch (ver) {
      case 1: w = 1; break;
      case 2: w = 2; break;
      case 3: w = 4; break;
      default:
        // 版本字节本身无法定位长度，只跳过该字节继续解析。
        g_errors.push_back(kErrVersion);
        ++pos;
        continue;
    }

    const std::size_t remaining = n - pos;
    if (remaining < 1 + w) {
      // 计数字段尚未完整，无法判断长度。
      g_errors.push_back(kErrTrunc);
      break;
    }
    const std::uint32_t count = readCount(data + pos + 1, w);
    const bool checksum = ver == 3;
    const std::uint64_t need = recordBytes(w, count, checksum);

    if (count > kMaxCount) {
      g_errors.push_back(kErrTooLong);
      // 长度已由头给出，按声明长度跳过整条坏记录。
      if (need > remaining) break;
      pos += static_cast<std::size_t>(need);
      continue;
    }
    if (need > remaining) {
      g_errors.push_back(kErrTrunc);
      break;
    }

    const std::uint8_t* body = data + pos + 1 + w;
    if (checksum) {
      std::uint8_t sum = 0;
      const std::uint32_t bytes = count * 4;
      for (std::uint32_t i = 0; i < bytes; ++i) sum += body[i];
      if (sum != body[bytes]) {
        g_errors.push_back(kErrChecksum);
        pos += static_cast<std::size_t>(need);
        continue;
      }
    }

    // 统计正值（非零）元素个数；两侧的零不计数，也不会被重复计数。
    std::uint32_t positives = 0;
    const std::uint8_t* p = body;
    for (std::uint32_t i = 0; i < count; ++i, p += 4) {
      const std::uint32_t v = std::uint32_t(p[0]) | (std::uint32_t(p[1]) << 8) |
                              (std::uint32_t(p[2]) << 16) | (std::uint32_t(p[3]) << 24);
      if (v != 0) ++positives;
    }
    out.push_back(static_cast<double>(positives));
    pos += static_cast<std::size_t>(need);
  }
  return out;
}

const std::vector<int>& errors() { return g_errors; }

}  // namespace core
