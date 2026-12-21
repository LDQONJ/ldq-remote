#pragma once

#include <cctype>
#include <cmath>
#include <cstdint>
#include <cstdio>
#include <cstdlib>
#include <map>
#include <string>
#include <vector>

namespace ldq::json {

struct Value {
  enum class Type { Null, Bool, Number, String, Array, Object };
  Type type = Type::Null;
  bool boolVal = false;
  double numVal = 0.0;
  std::string strVal;
  std::vector<Value> arrVal;
  std::map<std::string, Value> objVal;

  static Value null() { return {}; }
  static Value boolean(bool b) { Value v; v.type = Type::Bool; v.boolVal = b; return v; }
  static Value number(double n) { Value v; v.type = Type::Number; v.numVal = n; return v; }
  static Value string(std::string s) { Value v; v.type = Type::String; v.strVal = std::move(s); return v; }
  static Value array() { Value v; v.type = Type::Array; return v; }
  static Value object() { Value v; v.type = Type::Object; return v; }

  bool isObject() const { return type == Type::Object; }
  bool isArray() const { return type == Type::Array; }
  bool isString() const { return type == Type::String; }
  bool isNumber() const { return type == Type::Number; }
  bool isBool() const { return type == Type::Bool; }

  const Value* get(const std::string& key) const {
    if (!isObject()) return nullptr;
    auto it = objVal.find(key);
    return it == objVal.end() ? nullptr : &it->second;
  }
  std::string getString(const std::string& key, const std::string& def = "") const {
    auto* v = get(key);
    return (v && v->isString()) ? v->strVal : def;
  }
  bool getBool(const std::string& key, bool def = false) const {
    auto* v = get(key);
    return (v && v->isBool()) ? v->boolVal : def;
  }
  double getNumber(const std::string& key, double def = 0.0) const {
    auto* v = get(key);
    return (v && v->isNumber()) ? v->numVal : def;
  }
  int64_t getInt(const std::string& key, int64_t def = 0) const {
    auto* v = get(key);
    return (v && v->isNumber()) ? static_cast<int64_t>(v->numVal) : def;
  }
};

inline void appendUtf8(std::string& out, uint32_t cp) {
  if (cp <= 0x7Fu) {
    out.push_back(static_cast<char>(cp));
  } else if (cp <= 0x7FFu) {
    out.push_back(static_cast<char>(0xC0u | (cp >> 6)));
    out.push_back(static_cast<char>(0x80u | (cp & 0x3Fu)));
  } else if (cp <= 0xFFFFu) {
    out.push_back(static_cast<char>(0xE0u | (cp >> 12)));
    out.push_back(static_cast<char>(0x80u | ((cp >> 6) & 0x3Fu)));
    out.push_back(static_cast<char>(0x80u | (cp & 0x3Fu)));
  } else if (cp <= 0x10FFFFu) {
    out.push_back(static_cast<char>(0xF0u | (cp >> 18)));
    out.push_back(static_cast<char>(0x80u | ((cp >> 12) & 0x3Fu)));
    out.push_back(static_cast<char>(0x80u | ((cp >> 6) & 0x3Fu)));
    out.push_back(static_cast<char>(0x80u | (cp & 0x3Fu)));
  }
}

class Parser {
public:
  explicit Parser(const std::string& s) : s_(s) {}

  bool parse(Value& out) {
    skipWs();
    if (!parseValue(out, 0)) return false;
    skipWs();
    return pos_ == s_.size();
  }

private:
  const std::string& s_;
  size_t pos_ = 0;

  void skipWs() {
    while (pos_ < s_.size()) {
      unsigned char c = static_cast<unsigned char>(s_[pos_]);
      if (c == ' ' || c == '\t' || c == '\r' || c == '\n') pos_++;
      else break;
    }
  }

  bool parseHex4(uint32_t& out) {
    if (pos_ + 4 > s_.size()) return false;
    uint32_t v = 0;
    for (int i = 0; i < 4; ++i) {
      char c = s_[pos_++];
      v <<= 4;
      if (c >= '0' && c <= '9') v |= static_cast<uint32_t>(c - '0');
      else if (c >= 'a' && c <= 'f') v |= static_cast<uint32_t>(c - 'a' + 10);
      else if (c >= 'A' && c <= 'F') v |= static_cast<uint32_t>(c - 'A' + 10);
      else return false;
    }
    out = v;
    return true;
  }

  bool parseString(std::string& out) {
    if (pos_ >= s_.size() || s_[pos_] != '"') return false;
    pos_++;
    out.clear();
    while (pos_ < s_.size()) {
      char c = s_[pos_++];
      if (c == '"') return true;
      if (c == '\\') {
        if (pos_ >= s_.size()) return false;
        char e = s_[pos_++];
        switch (e) {
          case '"': out.push_back('"'); break;
          case '\\': out.push_back('\\'); break;
          case '/': out.push_back('/'); break;
          case 'b': out.push_back('\b'); break;
          case 'f': out.push_back('\f'); break;
          case 'n': out.push_back('\n'); break;
          case 'r': out.push_back('\r'); break;
          case 't': out.push_back('\t'); break;
          case 'u': {
            uint32_t cp = 0;
            if (!parseHex4(cp)) return false;
            if (cp >= 0xD800u && cp <= 0xDBFFu && pos_ + 2 <= s_.size() && s_[pos_] == '\\' && s_[pos_ + 1] == 'u') {
              pos_ += 2;
              uint32_t lo = 0;
              if (!parseHex4(lo)) return false;
              if (lo >= 0xDC00u && lo <= 0xDFFFu) {
                cp = 0x10000u + (((cp - 0xD800u) << 10) | (lo - 0xDC00u));
              }
            }
            appendUtf8(out, cp);
            break;
          }
          default: return false;
        }
      } else {
        out.push_back(c);
      }
    }
    return false;
  }

  bool parseNumber(double& out) {
    size_t start = pos_;
    if (pos_ < s_.size() && s_[pos_] == '-') pos_++;
    if (pos_ >= s_.size() || !std::isdigit(static_cast<unsigned char>(s_[pos_]))) return false;
    while (pos_ < s_.size() && std::isdigit(static_cast<unsigned char>(s_[pos_]))) pos_++;
    if (pos_ < s_.size() && s_[pos_] == '.') {
      pos_++;
      if (pos_ >= s_.size() || !std::isdigit(static_cast<unsigned char>(s_[pos_]))) return false;
      while (pos_ < s_.size() && std::isdigit(static_cast<unsigned char>(s_[pos_]))) pos_++;
    }
    if (pos_ < s_.size() && (s_[pos_] == 'e' || s_[pos_] == 'E')) {
      pos_++;
      if (pos_ < s_.size() && (s_[pos_] == '+' || s_[pos_] == '-')) pos_++;
      if (pos_ >= s_.size() || !std::isdigit(static_cast<unsigned char>(s_[pos_]))) return false;
      while (pos_ < s_.size() && std::isdigit(static_cast<unsigned char>(s_[pos_]))) pos_++;
    }
    std::string sub = s_.substr(start, pos_ - start);
    char* endp = nullptr;
    out = std::strtod(sub.c_str(), &endp);
    return endp && *endp == '\0';
  }

  bool parseValue(Value& out, int depth) {
    if (depth > 48) return false;
    skipWs();
    if (pos_ >= s_.size()) return false;
    char c = s_[pos_];
    if (c == 'n') {
      if (s_.compare(pos_, 4, "null") == 0) { pos_ += 4; out = Value::null(); return true; }
      return false;
    }
    if (c == 't') {
      if (s_.compare(pos_, 4, "true") == 0) { pos_ += 4; out = Value::boolean(true); return true; }
      return false;
    }
    if (c == 'f') {
      if (s_.compare(pos_, 5, "false") == 0) { pos_ += 5; out = Value::boolean(false); return true; }
      return false;
    }
    if (c == '"') {
      out = Value::string({});
      return parseString(out.strVal);
    }
    if (c == '[') {
      pos_++;
      out = Value::array();
      skipWs();
      if (pos_ < s_.size() && s_[pos_] == ']') { pos_++; return true; }
      for (;;) {
        Value item;
        if (!parseValue(item, depth + 1)) return false;
        out.arrVal.push_back(std::move(item));
        skipWs();
        if (pos_ >= s_.size()) return false;
        if (s_[pos_] == ']') { pos_++; return true; }
        if (s_[pos_] != ',') return false;
        pos_++;
      }
    }
    if (c == '{') {
      pos_++;
      out = Value::object();
      skipWs();
      if (pos_ < s_.size() && s_[pos_] == '}') { pos_++; return true; }
      for (;;) {
        skipWs();
        std::string key;
        if (!parseString(key)) return false;
        skipWs();
        if (pos_ >= s_.size() || s_[pos_] != ':') return false;
        pos_++;
        Value val;
        if (!parseValue(val, depth + 1)) return false;
        out.objVal[std::move(key)] = std::move(val);
        skipWs();
        if (pos_ >= s_.size()) return false;
        if (s_[pos_] == '}') { pos_++; return true; }
        if (s_[pos_] != ',') return false;
        pos_++;
      }
    }
    if (c == '-' || std::isdigit(static_cast<unsigned char>(c))) {
      double n = 0.0;
      if (!parseNumber(n)) return false;
      out = Value::number(n);
      return true;
    }
    return false;
  }
};

inline bool parse(const std::string& raw, Value& out) {
  Parser p(raw);
  return p.parse(out);
}

inline void appendEscapedString(std::string& out, const std::string& s) {
  out.push_back('"');
  for (unsigned char c : s) {
    switch (c) {
      case '"': out += "\\\""; break;
      case '\\': out += "\\\\"; break;
      case '\b': out += "\\b"; break;
      case '\f': out += "\\f"; break;
      case '\n': out += "\\n"; break;
      case '\r': out += "\\r"; break;
      case '\t': out += "\\t"; break;
      default:
        if (c < 0x20u) {
          char buf[8];
          std::snprintf(buf, sizeof(buf), "\\u%04x", c);
          out += buf;
        } else {
          out.push_back(static_cast<char>(c));
        }
        break;
    }
  }
  out.push_back('"');
}

inline void serializeValue(std::string& out, const Value& v) {
  switch (v.type) {
    case Value::Type::Null: out += "null"; break;
    case Value::Type::Bool: out += v.boolVal ? "true" : "false"; break;
    case Value::Type::Number: {
      char buf[64];
      double intPart = 0.0;
      if (v.numVal >= -9007199254740992.0 && v.numVal <= 9007199254740992.0 &&
          std::modf(v.numVal, &intPart) == 0.0) {
        std::snprintf(buf, sizeof(buf), "%lld", static_cast<long long>(v.numVal));
      } else {
        std::snprintf(buf, sizeof(buf), "%.6g", v.numVal);
      }
      out += buf;
      break;
    }
    case Value::Type::String: appendEscapedString(out, v.strVal); break;
    case Value::Type::Array:
      out.push_back('[');
      for (size_t i = 0; i < v.arrVal.size(); ++i) {
        if (i > 0) out.push_back(',');
        serializeValue(out, v.arrVal[i]);
      }
      out.push_back(']');
      break;
    case Value::Type::Object: {
      out.push_back('{');
      bool first = true;
      for (const auto& kv : v.objVal) {
        if (!first) out.push_back(',');
        first = false;
        appendEscapedString(out, kv.first);
        out.push_back(':');
        serializeValue(out, kv.second);
      }
      out.push_back('}');
      break;
    }
  }
}

inline std::string stringify(const Value& v) {
  std::string out;
  out.reserve(128);
  serializeValue(out, v);
  return out;
}

} // namespace ldq::json
