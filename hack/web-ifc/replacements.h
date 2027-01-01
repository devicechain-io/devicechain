// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.
//
// DeviceChain's replacements for functions of web-ifc 0.79, written from the mathematics. apply.py
// puts each section, named by its "//@@ file function" line (the file under src/cpp/web-ifc), where
// that function was. Nothing above the first of those lines goes into web-ifc. The one file that is
// replaced whole, intersect-ray-tri.h, is beside this one.

//@@ geometry/operations/boolean-utils/math.h signOneZero
	// DeviceChain's replacement, MPL 2.0 (https://mozilla.org/MPL/2.0/).
	// -1, 0 or 1 by the sign of x. Both zeros and NaN give 0.
	static double signOneZero(double x)
	{
		if (x > 0.0)
		{
			return 1.0;
		}
		if (x < 0.0)
		{
			return -1.0;
		}
		return 0.0;
	}

//@@ geometry/operations/boolean-utils/math.h PlanePlaneIsect
	// DeviceChain's replacement, MPL 2.0 (https://mozilla.org/MPL/2.0/).
	// The line shared by the planes dot(norm1, x) = d1 and dot(norm2, x) = d2.
	// Its direction is the unit vector along u = norm1 x norm2. Its point is the one nearest the
	// origin, which therefore also satisfies dot(u, x) = 0. Solving those three equations gives
	// x = -(d1 * (u x norm2) + d2 * (norm1 x u)) / |u|^2.
	// Parallel planes have u = 0 and no such line: every component comes out NaN.
	inline PlanePlaneIsectResult PlanePlaneIsect(const glm::dvec3& norm1, double d1, const glm::dvec3& norm2, double d2)
	{
		const glm::dvec3 u = glm::cross(norm1, norm2);
		const double length = glm::length(u);
		PlanePlaneIsectResult line;
		// The order of these operations is part of the result, down to the sign of a zero.
		line.pos = (-d1 * glm::cross(u, norm2) - d2 * glm::cross(norm1, u)) / (length * length);
		line.dir = glm::normalize(u);
		return line;
	}

//@@ geometry/operations/boolean-utils/math.h DistancePointToLineSegment2D
	// DeviceChain's replacement, MPL 2.0 (https://mozilla.org/MPL/2.0/).
	// The distance from p to the nearest point of the segment from v to w: p is projected onto the
	// line through them, and the parameter of the projection is limited to the segment's [0, 1].
	// A segment of no length is the point v. A parameter that is not a number (infinite input)
	// counts as 1, the end at w.
	static double DistancePointToLineSegment2D(const glm::dvec2& v, const glm::dvec2& w, const glm::dvec2& p)
	{
		const glm::dvec2 along = w - v;
		const double length = glm::distance(v, w);
		const double lengthSquared = length * length;
		if (lengthSquared == 0.0)
		{
			return glm::distance(p, v);
		}
		const double t = std::max(0.0, std::min(1.0, glm::dot(p - v, along) / lengthSquared));
		return glm::distance(p, v + t * along);
	}

//@@ geometry/operations/boolean-utils/math.h ToBary
	// DeviceChain's replacement, MPL 2.0 (https://mozilla.org/MPL/2.0/).
	// The barycentric coordinates (u, v, w) of pt in the triangle a, b, c: the weights, adding up to
	// one, whose weighted sum of the corners is pt projected onto the triangle's plane.
	// With the edges ab = b - a and ca = a - c, n = ab x ca is normal to the plane, and r = pt - a.
	// The gradient of v over the plane is (ca x n) / |n|^2 and that of w is (ab x n) / |n|^2, so
	// v = ca . (n x r) / |n|^2 and w = -ab . (r x n) / |n|^2. A triangle without area has n = 0 and
	// gives NaN. Where v is zero, its sign may differ from upstream's function; nothing calls this.
	static glm::dvec3 ToBary(const glm::dvec3& a, const glm::dvec3& b, const glm::dvec3& c, const glm::dvec3& pt)
	{
		const glm::dvec3 ab = b - a;
		const glm::dvec3 ca = a - c;
		const glm::dvec3 n = glm::cross(ab, ca);
		const glm::dvec3 r = pt - a;
		const double scale = 1.0 / glm::dot(n, n);
		const double v = glm::dot(ca, glm::cross(n, r)) * scale;
		const double w = -glm::dot(ab, glm::cross(r, n)) * scale;
		return glm::dvec3(1.0 - v - w, v, w);
	}

//@@ geometry/operations/boolean-utils/aabb.h Intersect
		// DeviceChain's replacement, MPL 2.0 (https://mozilla.org/MPL/2.0/).
		// Whether the ray from origin along dir meets the box, by slabs: each pair of faces bounds
		// the ray's parameter to an interval, and the ray meets the box when the three intervals
		// have a common part that is not behind the origin. Both tests allow the settable box
		// tolerance, in units of the parameter. A zero component of dir divides to an infinity; on
		// a face of its own slab that gives NaN, which std::min and std::max then treat by
		// argument order, and the order below is part of the result.
		bool Intersect(const Vec& origin, const Vec& dir) const
		{
			const double perX = 1.0 / dir.x;
			const double perY = 1.0 / dir.y;
			const double perZ = 1.0 / dir.z;
			const double x0 = (min.x - origin.x) * perX, x1 = (max.x - origin.x) * perX;
			const double y0 = (min.y - origin.y) * perY, y1 = (max.y - origin.y) * perY;
			const double z0 = (min.z - origin.z) * perZ, z1 = (max.z - origin.z) * perZ;
			const double enter = std::max(std::max(std::min(x0, x1), std::min(y0, y1)), std::min(z0, z1));
			const double leave = std::min(std::min(std::max(x0, x1), std::max(y0, y1)), std::max(z0, z1));
			return !(leave < -_TOLERANCE_BOUNDING_BOX) && !(enter > leave + _TOLERANCE_BOUNDING_BOX);
		}

//@@ geometry/operations/bim-geometry/aabb.cpp AABB::Intersect
    // DeviceChain's replacement, MPL 2.0 (https://mozilla.org/MPL/2.0/).
    // Whether the ray from origin along dir meets the box, by slabs: each pair of faces bounds
    // the ray's parameter to an interval, and the ray meets the box when the three intervals have
    // a common part that is not behind the origin, within EPS_SMALL in units of the parameter.
    bool AABB::Intersect(const Vec& origin, const Vec& dir) const
    {
        const double perX = 1.0 / dir.x;
        const double perY = 1.0 / dir.y;
        const double perZ = 1.0 / dir.z;
        const double x0 = (min.x - origin.x) * perX, x1 = (max.x - origin.x) * perX;
        const double y0 = (min.y - origin.y) * perY, y1 = (max.y - origin.y) * perY;
        const double z0 = (min.z - origin.z) * perZ, z1 = (max.z - origin.z) * perZ;
        const double enter = std::max(std::max(std::min(x0, x1), std::min(y0, y1)), std::min(z0, z1));
        const double leave = std::min(std::min(std::max(x0, x1), std::max(y0, y1)), std::max(z0, z1));
        return !(leave < -EPS_SMALL) && !(enter > leave + EPS_SMALL);
    }
