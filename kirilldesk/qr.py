"""Автономный генератор QR-кодов (ISO/IEC 18004, уровень коррекции L, версии 1–6) без внешних библиотек."""

from __future__ import annotations

# GF(256) для кодов Рида — Соломона (примитивный полином 0x11d)
_EXP = [0] * 512
_LOG = [0] * 256
_x = 1
for _i in range(255):
    _EXP[_i] = _x
    _LOG[_x] = _i
    _x <<= 1
    if _x & 0x100:
        _x ^= 0x11D
for _i in range(255, 512):
    _EXP[_i] = _EXP[_i - 255]


def _gf_mul(a: int, b: int) -> int:
    if a == 0 or b == 0:
        return 0
    return _EXP[_LOG[a] + _LOG[b]]


def _rs_generator(degree: int) -> list[int]:
    poly = [1]
    for i in range(degree):
        root = _EXP[i]
        nxt = [0] * (len(poly) + 1)
        for j, coef in enumerate(poly):
            nxt[j] ^= coef
            nxt[j + 1] ^= _gf_mul(coef, root)
        poly = nxt
    return poly


def _rs_remainder(data: list[int], ec_len: int) -> list[int]:
    gen = _rs_generator(ec_len)
    rem = [0] * ec_len
    for byte in data:
        factor = byte ^ rem[0]
        rem = rem[1:] + [0]
        if factor != 0:
            for j in range(ec_len):
                rem[j] ^= _gf_mul(gen[j + 1], factor)
    return rem


# Таблица версий 1..6 для уровня L:
# version: (size, total_data_cw, ec_cw_per_block, num_blocks, alignment_centers)
_VERSIONS: dict[int, tuple[int, int, int, int, list[int]]] = {
    1: (21, 19, 7, 1, []),
    2: (25, 34, 10, 1, [6, 18]),
    3: (29, 55, 15, 1, [6, 22]),
    4: (33, 80, 20, 1, [6, 26]),
    5: (37, 108, 26, 1, [6, 30]),
    6: (41, 136, 36, 2, [6, 34]),
}


def _select_version(byte_len: int) -> int:
    for v, (_, total_data_cw, _, _, _) in _VERSIONS.items():
        # 4 бита режима + 8 бит длины + 8*byte_len данных
        if 4 + 8 + 8 * byte_len <= total_data_cw * 8:
            return v
    raise ValueError(f"Строка слишком длинная для QR версий 1–6 ({byte_len} байт)")


def _encode_data(payload: bytes, version: int) -> list[int]:
    _, total_data_cw, ec_cw_total, num_blocks, _ = _VERSIONS[version]
    bits: list[int] = []

    def push(val: int, width: int) -> None:
        for shift in range(width - 1, -1, -1):
            bits.append((val >> shift) & 1)

    # Byte mode (0100)
    push(0b0100, 4)
    push(len(payload), 8)
    for b in payload:
        push(b, 8)

    capacity_bits = total_data_cw * 8
    # Терминатор до 4 нулей
    term = min(4, capacity_bits - len(bits))
    push(0, term)
    # Выравнивание до границы байта
    while len(bits) % 8 != 0:
        bits.append(0)

    data_cw: list[int] = []
    for i in range(0, len(bits), 8):
        byte = 0
        for bit in bits[i : i + 8]:
            byte = (byte << 1) | bit
        data_cw.append(byte)

    pad_bytes = (0xEC, 0x11)
    pad_idx = 0
    while len(data_cw) < total_data_cw:
        data_cw.append(pad_bytes[pad_idx & 1])
        pad_idx += 1

    block_data_len = total_data_cw // num_blocks
    block_ec_len = ec_cw_total // num_blocks

    data_blocks: list[list[int]] = []
    ec_blocks: list[list[int]] = []
    for b in range(num_blocks):
        chunk = data_cw[b * block_data_len : (b + 1) * block_data_len]
        data_blocks.append(chunk)
        ec_blocks.append(_rs_remainder(chunk, block_ec_len))

    result: list[int] = []
    for i in range(block_data_len):
        for blk in data_blocks:
            result.append(blk[i])
    for i in range(block_ec_len):
        for blk in ec_blocks:
            result.append(blk[i])
    return result


def _format_bits(mask: int) -> int:
    # EC Level L = 0b01
    data = (0b01 << 3) | (mask & 0b111)
    rem = data << 10
    gen = 0b10100110111
    for i in range(14, 9, -1):
        if (rem >> i) & 1:
            rem ^= gen << (i - 10)
    return ((data << 10) | rem) ^ 0x5412


def _mask_fn(mask: int, r: int, c: int) -> bool:
    if mask == 0:
        return (r + c) % 2 == 0
    if mask == 1:
        return r % 2 == 0
    if mask == 2:
        return c % 3 == 0
    if mask == 3:
        return (r + c) % 3 == 0
    if mask == 4:
        return (r // 2 + c // 3) % 2 == 0
    if mask == 5:
        return ((r * c) % 2 + (r * c) % 3) == 0
    if mask == 6:
        return (((r * c) % 2 + (r * c) % 3) % 2) == 0
    return (((r + c) % 2 + (r * c) % 3) % 2) == 0


def _penalty(matrix: list[list[int]]) -> int:
    n = len(matrix)
    score = 0
    # 1. Длинные серии одного цвета по строкам и столбцам
    for row in matrix:
        run = 1
        for c in range(1, n):
            if row[c] == row[c - 1]:
                run += 1
            else:
                if run >= 5:
                    score += 3 + (run - 5)
                run = 1
        if run >= 5:
            score += 3 + (run - 5)

    for c in range(n):
        run = 1
        for r in range(1, n):
            if matrix[r][c] == matrix[r - 1][c]:
                run += 1
            else:
                if run >= 5:
                    score += 3 + (run - 5)
                run = 1
        if run >= 5:
            score += 3 + (run - 5)

    # 2. Блоки 2x2 одного цвета
    for r in range(n - 1):
        for c in range(n - 1):
            v = matrix[r][c]
            if v == matrix[r][c + 1] == matrix[r + 1][c] == matrix[r + 1][c + 1]:
                score += 3

    # 3. Соотношение тёмных модулей к 50%
    dark = sum(sum(row) for row in matrix)
    percent = (dark * 100) // (n * n)
    score += abs(percent - 50) // 5 * 10
    return score


def _place_format(matrix: list[list[int]], mask: int) -> None:
    n = len(matrix)
    bits = _format_bits(mask)

    def bit(idx: int) -> int:
        # idx=0 — старший бит (MSB, позиция 14)
        return (bits >> (14 - idx)) & 1

    # Вокруг верхнего левого поискового узора
    coords_a = [
        (8, 0), (8, 1), (8, 2), (8, 3), (8, 4), (8, 5), (8, 7), (8, 8),
        (7, 8), (5, 8), (4, 8), (3, 8), (2, 8), (1, 8), (0, 8),
    ]
    for i, (r, c) in enumerate(coords_a):
        matrix[r][c] = bit(i)

    # Вокруг нижнего левого и верхнего правого узоров
    coords_b = [
        (n - 1, 8), (n - 2, 8), (n - 3, 8), (n - 4, 8), (n - 5, 8), (n - 6, 8), (n - 7, 8),
        (8, n - 8), (8, n - 7), (8, n - 6), (8, n - 5), (8, n - 4), (8, n - 3), (8, n - 2), (8, n - 1),
    ]
    for i, (r, c) in enumerate(coords_b):
        matrix[r][c] = bit(i)


def make_qr_matrix(text: str) -> list[list[int]]:
    """Строит матрицу QR-кода (0 = белый, 1 = чёрный) без внешней рамки."""
    payload = text.encode("utf-8")
    version = _select_version(len(payload))
    n, _, _, _, align = _VERSIONS[version]
    codewords = _encode_data(payload, version)

    base = [[0] * n for _ in range(n)]
    reserved = [[False] * n for _ in range(n)]

    def set_func(r: int, c: int, val: int) -> None:
        if 0 <= r < n and 0 <= c < n:
            base[r][c] = val
            reserved[r][c] = True

    # Поисковые узоры + разделители
    def draw_finder(tr: int, tc: int) -> None:
        for dr in range(-1, 8):
            for dc in range(-1, 8):
                r, c = tr + dr, tc + dc
                if 0 <= r < n and 0 <= c < n:
                    in_outer = 0 <= dr <= 6 and 0 <= dc <= 6
                    is_border = dr in (0, 6) or dc in (0, 6)
                    is_center = 2 <= dr <= 4 and 2 <= dc <= 4
                    set_func(r, c, 1 if (in_outer and (is_border or is_center)) else 0)

    draw_finder(0, 0)
    draw_finder(0, n - 7)
    draw_finder(n - 7, 0)

    # Синхронизирующие линии
    for i in range(8, n - 8):
        val = 1 if i % 2 == 0 else 0
        set_func(6, i, val)
        set_func(i, 6, val)

    # Выравнивающие узоры
    for ar in align:
        for ac in align:
            if reserved[ar][ac]:
                continue
            for dr in range(-2, 3):
                for dc in range(-2, 3):
                    val = 1 if (max(abs(dr), abs(dc)) in (0, 2)) else 0
                    set_func(ar + dr, ac + dc, val)

    # Резерв под форматную информацию + обязательный тёмный модуль
    for i in range(9):
        if not reserved[8][i]:
            reserved[8][i] = True
        if not reserved[i][8]:
            reserved[i][8] = True
    for i in range(n - 8, n):
        reserved[8][i] = True
        reserved[i][8] = True
    set_func(4 * version + 9, 8, 1)

    # Заполнение битами данных змейкой справа налево
    data_bits: list[int] = []
    for cw in codewords:
        for shift in range(7, -1, -1):
            data_bits.append((cw >> shift) & 1)

    bit_idx = 0
    col = n - 1
    upward = True
    while col > 0:
        if col == 6:
            col -= 1
        rows = range(n - 1, -1, -1) if upward else range(n)
        for r in rows:
            for c in (col, col - 1):
                if not reserved[r][c]:
                    base[r][c] = data_bits[bit_idx] if bit_idx < len(data_bits) else 0
                    bit_idx += 1
        upward = not upward
        col -= 2

    # Подбор оптимальной маски (0..7)
    best_matrix: list[list[int]] | None = None
    best_score = 10**9
    for mask in range(8):
        candidate = [row[:] for row in base]
        for r in range(n):
            for c in range(n):
                if not reserved[r][c] and _mask_fn(mask, r, c):
                    candidate[r][c] ^= 1
        _place_format(candidate, mask)
        sc = _penalty(candidate)
        if sc < best_score:
            best_score = sc
            best_matrix = candidate

    assert best_matrix is not None
    return best_matrix


def render_svg(text: str, border: int = 3) -> str:
    """Генерирует компактный SVG QR-код."""
    m = make_qr_matrix(text)
    n = len(m)
    size = n + border * 2
    rects: list[str] = []
    for r, row in enumerate(m):
        c = 0
        while c < n:
            if row[c]:
                start = c
                while c < n and row[c]:
                    c += 1
                rects.append(f'<rect x="{start + border}" y="{r + border}" width="{c - start}" height="1"/>')
            else:
                c += 1
    return (
        f'<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 {size} {size}" shape-rendering="crispEdges">'
        f'<rect width="{size}" height="{size}" fill="#ffffff"/>'
        f'<g fill="#111827">{"".join(rects)}</g></svg>'
    )


def render_ascii(text: str, border: int = 2) -> str:
    """Компактный QR-код для вывода прямо в терминал Windows."""
    m = make_qr_matrix(text)
    n = len(m)
    full = [[0] * (n + border * 2) for _ in range(border)]
    for row in m:
        full.append([0] * border + row + [0] * border)
    full.extend([[0] * (n + border * 2) for _ in range(border)])

    lines: list[str] = []
    for r in range(0, len(full), 2):
        top = full[r]
        bot = full[r + 1] if r + 1 < len(full) else [0] * len(top)
        line = []
        for t, b in zip(top, bot):
            # Инвертируем для тёмного терминала (0 = светлый фон QR)
            if not t and not b:
                line.append("█")
            elif not t and b:
                line.append("▀")
            elif t and not b:
                line.append("▄")
            else:
                line.append(" ")
        lines.append("".join(line))
    return "\n".join(lines)
